// Copyright (c) 2026 Hygon Information Technology Co., Ltd.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func captureConsole(t *testing.T, run func()) string {
	t.Helper()
	old := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	defer func() { os.Stdout = old; r.Close(); w.Close() }()
	run()
	w.Close()
	os.Stdout = old
	b, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestConsoleDoesNotMergeDifferentErrors(t *testing.T) {
	h := fakeVerifier(t, "")
	h.v.calls = []M{
		{"layer": "c", "operation": "vbusy", "id": 0, "status": "FAIL", "error": "Failed to query virtual device information.", "probe": M{"code": 12}},
		{"layer": "go", "operation": "vbusy", "id": 0, "status": "FAIL", "error": "timeout"},
	}
	lines := consoleFailures(h.v.failureDetails())
	if len(lines) != 2 || !strings.Contains(strings.Join(lines, "\n"), "timeout") {
		t.Fatalf("different failures must stay distinguishable: %v", lines)
	}
}

func TestStartupFailuresPrintExitCode(t *testing.T) {
	entry, err := filepath.Abs("../verify.sh")
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"--go"}, {"--go", "/nonexistent/vhcu-compiler"}} {
		cmd := exec.Command("sh", append([]string{entry}, args...)...)
		out, err := cmd.CombinedOutput()
		exit, ok := err.(*exec.ExitError)
		if !ok || exit.ExitCode() != 2 || !strings.Contains(string(out), "退出码：2") {
			t.Fatalf("startup error must explain its exit code: %s, %v", out, err)
		}
	}
	oldArgs := os.Args
	os.Args = []string{"runner", "--unknown-option"}
	defer func() { os.Args = oldArgs }()
	out := captureConsole(t, func() {
		oldErr := os.Stderr
		os.Stderr = os.Stdout
		defer func() { os.Stderr = oldErr }()
		if code := mainExit(); code != 2 {
			t.Fatalf("invalid arguments returned %d", code)
		}
	})
	if !strings.Contains(out, "退出码：2") {
		t.Fatal(out)
	}
}

func TestInterruptedReportMatchesShellExitCode(t *testing.T) {
	h := fakeVerifier(t, "")
	ctx, cancel := context.WithCancel(context.Background())
	h.v.ctx = ctx
	cancel()
	h.v.note("runner", "FAIL", "context canceled")
	code, err := h.v.saveReports()
	if err != nil || code != 130 {
		t.Fatal(code, err)
	}
	b, err := os.ReadFile(filepath.Join(h.v.output, "summary.txt"))
	if err != nil || !strings.Contains(string(b), "退出码：130（测试中断）") {
		t.Fatal(string(b), err)
	}
}

func TestDefaultConsoleIsConciseAndChinese(t *testing.T) {
	h := fakeVerifier(t, "")
	v := h.v
	for _, id := range []int{0, 1} {
		v.calls = append(v.calls, M{"layer": "c", "operation": "vbusy", "id": id, "status": "FAIL", "error": "Failed to query virtual device information.", "probe": M{"code": 12}, "stdout_file": "raw/technical.stdout.txt"}, M{"layer": "go", "operation": "vbusy", "id": id, "status": "FAIL", "error": "Error dmiGetVDevBusyPercent: Failed to query virtual device information."})
	}
	v.calls = append(v.calls, M{"layer": "hy", "operation": "vbusy", "status": "N/A"})
	out := v.consoleText("FAIL", 55, v.failureDetails(), 1)
	for _, want := range []string{"发现异常", "55 项一致", "虚拟卡 0", "虚拟卡 1", "利用率查询失败", "C、Go", "C 状态码 12", "退出码：1", "详细报告："} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q: %s", want, out)
		}
	}
	for _, unwanted := range []string{"stdout_file", "technical.stdout.txt", "Failures requiring", "vbusy", "[PASS]"} {
		if strings.Contains(out, unwanted) {
			t.Fatalf("developer detail %q in default console: %s", unwanted, out)
		}
	}
	if strings.Count(out, "利用率查询失败") != 2 {
		t.Fatalf("C/Go failures must be grouped per virtual card: %s", out)
	}
}

func TestRecordIsQuietUnlessVerbose(t *testing.T) {
	h := fakeVerifier(t, "")
	out := captureConsole(t, func() { h.v.record("c", "vbusy", M{"status": "FAIL", "error": "raw error"}, 0) })
	if out != "" || len(h.v.calls) != 1 {
		t.Fatalf("default logging should stay in reports: %q", out)
	}
	h.v.args.Verbose = true
	out = captureConsole(t, func() { h.v.record("c", "vbusy", M{"status": "FAIL", "error": "raw error"}, 0) })
	if !strings.Contains(out, "[FAIL]") || !strings.Contains(out, "vbusy") {
		t.Fatal(out)
	}
	a, err := arguments([]string{"--verbose"})
	if err != nil || !a.Verbose {
		t.Fatal(a, err)
	}
}

func TestConciseConsolePreservesIncompleteAndComparisonErrors(t *testing.T) {
	h := fakeVerifier(t, "")
	v := h.v
	v.checks = []M{{"status": "SKIP", "name": "single-vHCU"}}
	out := v.consoleText("PARTIAL", 3, nil, 0)
	if !strings.Contains(out, "部分完成") || !strings.Contains(out, "未执行") || !strings.Contains(out, "退出码：0") {
		t.Fatal(out)
	}
	v.checks = []M{{"status": "FAIL", "name": "vinfo[1].cus", "values": M{"hy": 8, "c": 8, "go": 4}}}
	out = v.consoleText("FAIL", 3, v.failureDetails(), 1)
	if !strings.Contains(out, "虚拟卡 1") || !strings.Contains(out, "计算单元数") || !strings.Contains(out, "不一致") {
		t.Fatal(out)
	}
	out = v.consoleText("INCOMPLETE", 0, nil, 2)
	if !strings.Contains(out, "未完成") || !strings.Contains(out, "退出码：2") {
		t.Fatal(out)
	}
}
