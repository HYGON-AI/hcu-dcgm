// Copyright (c) 2026 Hygon Information Technology Co., Ltd.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

func seconds(n float64) time.Duration { return time.Duration(n * float64(time.Second)) }
func elapsed(t time.Time) float64     { return float64(time.Since(t).Microseconds()) / 1e6 }
func saveOutput(r M, raw, label, stdout, stderr string) {
	for channel, value := range map[string]string{"stdout": stdout, "stderr": stderr} {
		path := filepath.Join(raw, label+"."+channel+".txt")
		r[channel] = value
		r[channel+"_file"] = path
		if err := os.WriteFile(path, []byte(value), 0600); err != nil {
			r["status"], r["error"] = "FAIL", "raw output write failed: "+err.Error()
		}
	}
}

// Kill and reap the process group before the caller can attempt recovery.
// Output goes straight to files so inherited pipes cannot hang Wait on timeout.
func runProcess(ctx context.Context, command []string, raw, label string, timeout float64, env []string, cwd string) M {
	started := time.Now()
	r := M{"command": command, "status": "FAIL", "returncode": nil}
	outPath := filepath.Join(raw, label+".stdout.txt")
	errPath := filepath.Join(raw, label+".stderr.txt")
	r["stdout_file"], r["stderr_file"] = outPath, errPath
	out, err := os.OpenFile(outPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		r["error"] = err.Error()
		return r
	}
	defer out.Close()
	stderr, err := os.OpenFile(errPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		r["error"] = err.Error()
		return r
	}
	defer stderr.Close()
	cmd := exec.Command(command[0], command[1:]...)
	cmd.Dir = cwd
	cmd.Env = env
	cmd.Stdout = out
	cmd.Stderr = stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err = ctx.Err(); err == nil {
		err = cmd.Start()
	}
	if err != nil {
		r["error"] = err.Error()
	} else {
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		timer := time.NewTimer(seconds(timeout))
		defer timer.Stop()
		select {
		case err = <-done:
		case <-timer.C:
			r["error"] = fmt.Sprintf("timeout after %g seconds; write outcome may be unknown", timeout)
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			err = <-done
		case <-ctx.Done():
			r["error"] = "interrupted; write outcome may be unknown"
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			err = <-done
		}
		r["returncode"] = cmd.ProcessState.ExitCode()
		if status, ok := cmd.ProcessState.Sys().(syscall.WaitStatus); ok && status.Signaled() {
			r["signal"] = int(status.Signal())
		}
		if err == nil && r["error"] == nil {
			r["status"] = "PASS"
		} else if r["error"] == nil {
			r["error"] = err.Error()
		}
	}
	stdout, _ := os.ReadFile(outPath)
	stderrBytes, _ := os.ReadFile(errPath)
	r["stdout"], r["stderr"], r["elapsed_s"] = string(stdout), string(stderrBytes), elapsed(started)
	return r
}

func decodeProbe(r M) M {
	var frame string
	for _, line := range strings.Split(text(r["stdout"]), "\n") {
		if strings.HasPrefix(line, prefix) {
			frame = strings.TrimPrefix(line, prefix)
		}
	}
	if frame == "" {
		r["status"] = "FAIL"
		if r["error"] == nil {
			r["error"] = "probe returned no JSON frame"
		}
		return r
	}
	var envelope M
	if err := decode(frame, &envelope); err != nil {
		r["status"], r["error"] = "FAIL", "invalid JSON frame: "+err.Error()
		return r
	}
	r["probe"] = envelope
	if ok(r) && envelope["ok"] == true {
		r["data"] = envelope["data"]
	} else {
		r["status"] = "FAIL"
		if envelope["error"] != nil {
			r["error"] = envelope["error"]
		}
		if r["error"] == nil {
			r["error"] = "probe failed"
		}
	}
	return r
}

type GoService struct {
	cmd      *exec.Cmd
	stdin    io.WriteCloser
	stdout   *os.File
	log      *os.File
	raw      string
	active   bool
	lines    chan string
	scanDone chan error
	done     chan struct{}
	stopRead chan struct{}
	stopOnce sync.Once
	waitErr  error // read only after <-done
}

func startGo(ctx context.Context, binary, raw string) (*GoService, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	log, err := os.OpenFile(filepath.Join(raw, "go-worker.stderr.txt"), os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(binary, "serve")
	cmd.Stderr = log
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	in, err := cmd.StdinPipe()
	if err != nil {
		log.Close()
		return nil, err
	}
	read, write, err := os.Pipe()
	if err != nil {
		in.Close()
		log.Close()
		return nil, err
	}
	cmd.Stdout = write
	if err = cmd.Start(); err != nil {
		in.Close()
		read.Close()
		write.Close()
		log.Close()
		return nil, err
	}
	write.Close()
	s := &GoService{cmd: cmd, stdin: in, stdout: read, log: log, raw: raw, active: true, lines: make(chan string, 32), scanDone: make(chan error, 1), done: make(chan struct{}), stopRead: make(chan struct{})}
	go func() { s.waitErr = cmd.Wait(); close(s.done) }()
	go func() {
		scanner := bufio.NewScanner(read)
		scanner.Buffer(make([]byte, 65536), 16*1024*1024)
		for scanner.Scan() {
			select {
			case s.lines <- scanner.Text():
			case <-s.stopRead:
				return
			}
		}
		s.scanDone <- scanner.Err()
		close(s.lines)
	}()
	return s, nil
}
func (s *GoService) stop() {
	s.active = false
	s.stopOnce.Do(func() {
		select {
		case <-s.done:
		default:
			_ = syscall.Kill(-s.cmd.Process.Pid, syscall.SIGKILL)
		}
		<-s.done
		close(s.stopRead)
		s.stdin.Close()
		s.stdout.Close()
	})
}
func (s *GoService) receive(ctx context.Context, label string, timeout float64) (r M) {
	started := time.Now()
	consumed := []string{}
	r = M{"status": "PASS", "returncode": nil, "pid": s.cmd.Process.Pid, "stderr": "", "stderr_file": filepath.Join(s.raw, "go-worker.stderr.txt")}
	defer func() {
		r["stdout"] = strings.Join(consumed, "\n")
		r["elapsed_s"] = elapsed(started)
		path := filepath.Join(s.raw, label+".stdout.txt")
		r["stdout_file"] = path
		if err := os.WriteFile(path, []byte(text(r["stdout"])), 0600); err != nil {
			r["status"], r["error"] = "FAIL", err.Error()
		}
	}()
	timer := time.NewTimer(seconds(timeout))
	defer timer.Stop()
	for {
		select {
		case line, open := <-s.lines:
			if !open {
				r["status"], r["error"] = "FAIL", "Go worker exited before response"
				s.stop()
				r["returncode"] = s.cmd.ProcessState.ExitCode()
				return r
			}
			consumed = append(consumed, line)
			if strings.HasPrefix(line, prefix) {
				r["stdout"] = strings.Join(consumed, "\n")
				return decodeProbe(r)
			}
		case <-timer.C:
			r["error"] = "Go worker timeout; initialization/API did not finish"
		case <-ctx.Done():
			r["error"] = "interrupted; write outcome may be unknown"
		}
		if r["error"] != nil {
			r["status"] = "FAIL"
			s.stop()
			r["returncode"] = s.cmd.ProcessState.ExitCode()
			return r
		}
	}
}
func (s *GoService) call(ctx context.Context, op string, id, cus, mem int, label string, timeout float64) M {
	if !s.active {
		return M{"status": "SKIP", "error": "Go process unavailable; API was not called"}
	}
	if ctx.Err() != nil {
		s.stop()
		return M{"status": "SKIP", "error": "interrupted before request; API was not called"}
	}
	request, _ := json.Marshal(M{"op": op, "id": id, "cus": cus, "mem": mem})
	if _, err := s.stdin.Write(append(request, '\n')); err != nil {
		s.stop()
		return M{"status": "FAIL", "error": err.Error()}
	}
	// receive also handles the window immediately following the request write.
	return s.receive(ctx, label, timeout)
}
func (s *GoService) close(timeout float64) M {
	defer s.log.Close()
	if !s.active {
		s.stop()
		return M{"status": "SKIP", "error": "Go process unavailable; public shutdown not confirmed"}
	}
	_ = s.stdin.Close()
	r := s.receive(context.Background(), "go-shutdown", timeout)
	timer := time.NewTimer(seconds(timeout))
	defer timer.Stop()
	select {
	case <-s.done:
		if s.waitErr != nil {
			r["status"], r["error"] = "FAIL", s.waitErr.Error()
		}
	case <-timer.C:
		r["status"], r["error"] = "FAIL", "Go shutdown timeout"
	}
	s.stop()
	return r
}

func (v *Verifier) hyCommand(op string, id, cus, mem int) ([]string, string) {
	p := []string{v.args.HY, "virtual"}
	n := strconvID(id)
	var args []string
	parser := ""
	switch op {
	case "help":
		args = []string{"--help"}
		parser = "help"
	case "version":
		args = []string{"--version"}
		parser = "version"
	case "count":
		args = []string{"--show-device-info"}
		parser = "plist"
	case "vlist":
		args = []string{"--show-vdevice-info"}
		parser = "vlist"
	case "pinfo", "pbusy":
		args = []string{"--device", n, "--show-device-info"}
		parser = "pinfo"
	case "vinfo", "vbusy":
		args = []string{"--vdevice", n, "--show-vdevice-info"}
		parser = "vinfo"
	case "remaining":
		args = []string{"--device", n, "--show-remaining-info"}
		parser = "remaining"
	case "encryption":
		args = []string{"--show-encrypted-status"}
		parser = "encryption"
	case "encrypt":
		flag := "--disable-encrypted"
		if id != 0 {
			flag = "--enable-encrypted"
		}
		args = []string{flag}
	case "create":
		args = []string{"--device", n, "--create-vdevices", "1", "--vdevice-compute-units", strconvID(cus), "--vdevice-memory-size", strconvID(mem)}
	case "update":
		cu, mm := strconvID(cus), strconvID(mem)
		if cus == -1 {
			cu = "*"
		}
		if mem == -1 {
			mm = "*"
		}
		args = []string{"--vdevice", n, "--update-vdevice", cu + "," + mm}
	case "destroy":
		args = []string{"--vdevice", n, "--destroy-vdevices"}
	case "destroy_all":
		args = []string{"--device", n, "--destroy-vdevices"}
	case "bdf":
		return []string{v.args.HY, "-d", n, "--showbus"}, "bdf"
	default:
		return nil, ""
	}
	return append(p, args...), parser
}
func strconvID(id int) string { return fmt.Sprint(id) }
func (v *Verifier) call(layer, op string, id, cus, mem int) M {
	if !v.layerEnabled(layer) {
		return M{"status": "N/A", "error": "layer not selected"}
	}
	if v.external != nil {
		r := v.external(layer, op, id, cus, mem)
		r["request"] = M{"id": id, "cus": cus, "mem": mem}
		return v.record(layer, op, r, id)
	}
	label := fmt.Sprintf("%04d-%s-%s-%d", len(v.calls), layer, op, id)
	var r M
	switch layer {
	case "c":
		if v.cBinary == "" {
			r = M{"status": "SKIP", "error": "C build unavailable; C API was not called"}
		} else {
			r = decodeProbe(runProcess(v.ctx, []string{v.cBinary, op, strconvID(id), strconvID(cus), strconvID(mem)}, v.raw, label, v.args.Timeout, nil, ""))
		}
	case "go":
		if v.goService == nil {
			r = M{"status": "SKIP", "error": "Go build unavailable; API was not called"}
		} else {
			r = v.goService.call(v.ctx, op, id, cus, mem, label, v.args.Timeout)
		}
	case "hy":
		command, parser := v.hyCommand(op, id, cus, mem)
		if command == nil {
			r = M{"status": "N/A", "error": "no equivalent hy-smi virtual command"}
			break
		}
		r = runProcess(v.ctx, command, v.raw, label, v.args.Timeout, nil, "")
		if ok(r) {
			var parsed any = M{}
			var err error
			if cliError.MatchString(clean(text(r["stdout"]) + "\n" + text(r["stderr"]))) {
				err = errors.New("CLI reported an error despite exit code 0")
			} else if parser != "" {
				parsed, err = parseHY(parser, text(r["stdout"]))
			}
			if err != nil {
				r["status"], r["error"] = "FAIL", err.Error()
			} else {
				if op == "count" {
					parsed = M{"count": len(records(parsed)), "devices": parsed}
				}
				if op == "vbusy" || op == "pbusy" {
					parsed = M{"busy": field(parsed, "busy")}
					if field(parsed, "busy") == nil {
						r["status"], r["error"] = "N/A", "CLI does not expose busy in this output"
					}
				}
				r["data"] = parsed
			}
		} else if r["error"] == fmt.Sprintf("exit status %v", r["returncode"]) {
			message := strings.TrimSpace(clean(text(r["stderr"])))
			if message == "" {
				message = strings.TrimSpace(clean(text(r["stdout"])))
			}
			if message != "" {
				r["process_error"] = r["error"]
				r["error"] = message
			}
		}
	}
	r["request"] = M{"id": id, "cus": cus, "mem": mem}
	return v.record(layer, op, r, id)
}
func (v *Verifier) triplet(op string, id int, fields, dynamic []string) map[string]M {
	results := map[string]M{}
	for _, layer := range layers {
		results[layer] = v.call(layer, op, id, 0, 0)
	}
	for _, k := range fields {
		values := M{}
		for _, layer := range layers {
			values[layer] = data(results[layer], k)
		}
		dyn := false
		for _, d := range dynamic {
			dyn = dyn || d == k
		}
		v.compare(fmt.Sprintf("%s[%d].%s", op, id, k), values, dyn)
	}
	return results
}
func allOK(results map[string]M) bool {
	for _, layer := range layers {
		if !ok(results[layer]) {
			return false
		}
	}
	return true
}
