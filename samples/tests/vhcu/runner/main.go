// Copyright (c) 2026 Hygon Information Technology Co., Ltd.
// SPDX-License-Identifier: Apache-2.0
// Native coordinator for verify.sh. Only the C/Go probes call device APIs.
package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"math/big"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

type M = map[string]any

var layers = []string{"hy", "c", "go"}

const prefix = "VHCU_JSON:"

var ansi = regexp.MustCompile("\x1b\\[[0-?]*[ -/]*[@-~]")
var cliError = regexp.MustCompile(`(?im)^\s*(?:error\s*:|failed\b|failure\b)`)

func clean(s string) string { return ansi.ReplaceAllString(s, "") }
func field(v any, k string) any {
	if m, ok := v.(map[string]any); ok {
		return m[k]
	}
	return nil
}
func object(v any) M {
	if m, ok := v.(map[string]any); ok {
		return m
	}
	return M{}
}
func records(v any) []M {
	var out []M
	switch list := v.(type) {
	case []M:
		return list
	case []any:
		for _, x := range list {
			if m, ok := x.(map[string]any); ok {
				out = append(out, m)
			}
		}
	}
	return out
}
func decode(s string, v any) error {
	d := json.NewDecoder(strings.NewReader(s))
	d.UseNumber()
	return d.Decode(v)
}
func number(v any) (*big.Rat, bool) {
	switch v.(type) {
	case json.Number, int, int32, int64, uint, uint32, uint64, float64, float32:
		n, ok := new(big.Rat).SetString(fmt.Sprint(v))
		return n, ok
	}
	return nil, false
}
func equal(a, b any) bool {
	if x, ok := number(a); ok {
		y, ok := number(b)
		return ok && x.Cmp(y) == 0
	}
	return reflect.DeepEqual(a, b)
}
func integer(v any) int { n, _ := strconv.ParseInt(fmt.Sprint(v), 10, 64); return int(n) }
func text(v any) string {
	if v == nil {
		return ""
	}
	return fmt.Sprint(v)
}
func ok(r M) bool { return r["status"] == "PASS" }
func data(r M, k string) any {
	if !ok(r) || r["fallback_error"] != nil {
		return nil
	}
	return field(r["data"], k)
}
func sortedIDs(m map[int]M) []int {
	out := []int{}
	for id := range m {
		out = append(out, id)
	}
	sort.Ints(out)
	return out
}
func listIDs(list []M) []int {
	ids := []int{}
	for _, m := range list {
		ids = append(ids, integer(m["id"]))
	}
	sort.Ints(ids)
	return ids
}
func ints(v any) []int {
	out := []int{}
	switch list := v.(type) {
	case []int:
		out = append(out, list...)
	case []any:
		for _, x := range list {
			out = append(out, integer(x))
		}
	}
	sort.Ints(out)
	return out
}
func sameIdentity(a, b M) bool {
	if b == nil {
		return false
	}
	for _, k := range []string{"physical_id", "cus", "memory_total"} {
		if a[k] == nil || b[k] == nil || !equal(a[k], b[k]) {
			return false
		}
	}
	return true
}
func claimCreated(before, after map[int]M, physical, cus, mem int) (int, error) {
	for id, v := range before {
		if !sameIdentity(v, after[id]) {
			return 0, fmt.Errorf("existing device %d changed during creation", id)
		}
	}
	added := []int{}
	for id := range after {
		if _, exists := before[id]; !exists {
			added = append(added, id)
		}
	}
	if len(added) != 1 {
		return 0, fmt.Errorf("creation ownership ambiguous: new IDs %v", added)
	}
	expected := M{"physical_id": physical, "cus": cus, "memory_total": int64(mem) * 1048576}
	if !sameIdentity(expected, after[added[0]]) {
		return 0, errors.New("new resources do not match request")
	}
	return added[0], nil
}

func parseHY(op, s string) (any, error) {
	s = clean(s)
	if cliError.MatchString(s) {
		return nil, fmt.Errorf("CLI error text: %.300s", strings.TrimSpace(s))
	}
	switch op {
	case "encryption":
		m := regexp.MustCompile(`(?i)Encrypted status:\s*(Enable|Disable)`).FindStringSubmatch(s)
		if m == nil {
			return nil, errors.New("encrypted status absent")
		}
		return M{"enabled": strings.EqualFold(m[1], "Enable")}, nil
	case "bdf":
		m := regexp.MustCompile(`\b[0-9a-fA-F]{4}:[0-9a-fA-F]{2}:[0-9a-fA-F]{2}\.[0-7]\b`).FindString(s)
		if m == "" {
			return nil, errors.New("BDF absent")
		}
		return M{"bdf": strings.ToLower(m)}, nil
	case "help", "version":
		if strings.TrimSpace(s) == "" {
			return nil, errors.New("empty help/version output")
		}
		return M{"text": strings.TrimSpace(s)}, nil
	}
	header := regexp.MustCompile(`(?i)^\s*(Virtual Device|Device)\s+(\d+)\s*:`)
	value := regexp.MustCompile(`^\s*([^:]+):\s*(\d+)`)
	keys := map[string]string{"physical device": "physical_id", "compute units": "cus", "global memory": "memory_total", "usage memory": "memory_used", "remaining compute units": "remaining_cus", "remaining memories": "remaining_memory", "container id": "container_id", "busy percent": "busy", "usage": "busy", "utilization": "busy"}
	list := []M{}
	var current M
	for _, line := range strings.Split(s, "\n") {
		if m := header.FindStringSubmatch(line); m != nil {
			current = M{"id": json.Number(m[2])}
			list = append(list, current)
			continue
		}
		if current == nil {
			continue
		}
		if m := value.FindStringSubmatch(line); m != nil {
			if k := keys[strings.ToLower(strings.TrimSpace(m[1]))]; k != "" {
				current[k] = json.Number(m[2])
			}
		}
	}
	required := []string{"cus", "memory_total", "physical_id"}
	if op == "vlist" || op == "plist" {
		if len(list) == 0 && !regexp.MustCompile(`(?i)no\s+(?:virtual\s+)?devices?\b|virtual device count\s*:\s*0`).MatchString(s) {
			return nil, errors.New("no recognizable records or explicit empty-list message")
		}
	} else {
		if len(list) != 1 {
			return nil, fmt.Errorf("expected one device record, got %d", len(list))
		}
		if op == "remaining" {
			required = []string{"remaining_cus", "remaining_memory"}
		}
	}
	for _, item := range list {
		for _, k := range required {
			if item[k] == nil {
				return nil, fmt.Errorf("required CLI field %s absent", k)
			}
		}
	}
	if op == "vlist" || op == "plist" {
		return list, nil
	}
	return list[0], nil
}

func compareValues(values M, dynamic bool, tolerance *float64) M {
	missing := []string{}
	present := []any{}
	for _, layer := range layers {
		if values[layer] == nil {
			missing = append(missing, layer)
		} else {
			present = append(present, values[layer])
		}
	}
	same := len(present) >= 2
	for i := 1; i < len(present); i++ {
		same = same && equal(present[0], present[i])
	}
	if dynamic && tolerance != nil && len(present) >= 2 {
		min, max := math.Inf(1), math.Inf(-1)
		for _, x := range present {
			n, err := strconv.ParseFloat(fmt.Sprint(x), 64)
			if err != nil {
				n = math.NaN()
			}
			min = math.Min(min, n)
			max = math.Max(max, n)
		}
		same = max-min <= *tolerance
	}
	status := "PASS"
	switch {
	case len(present) < 2:
		status = "N/A"
	case dynamic && tolerance == nil && !same:
		status = "WARN"
	case !same:
		status = "FAIL"
	case len(missing) > 0:
		status = "N/A"
	}
	return M{"status": status, "values": values, "missing": missing, "dynamic": dynamic}
}

type Args struct {
	Device                               int
	HasDevice, Write, Encryption, All    bool
	Verbose                              bool
	SelectHY, SelectC, SelectGo          bool
	HY, CC, Go, Output                   string
	Timeout, GoTimeout, BuildTimeout     float64
	Tolerance                            *float64
	CUs, Memory, UpdateCUs, UpdateMemory int
}

func arguments(argv []string) (Args, error) {
	a := Args{}
	f := flag.NewFlagSet("verify.sh", flag.ContinueOnError)
	f.SetOutput(io.Discard)
	hy, err := exec.LookPath("hy-smi")
	if err != nil {
		hy = "/opt/hyhal/bin/hy-smi"
	}
	f.IntVar(&a.Device, "device", -1, "physical card ID")
	f.BoolVar(&a.Write, "write-test", false, "explicit write tests")
	f.BoolVar(&a.All, "all", false, "run all checks with write tests")
	f.BoolVar(&a.Encryption, "encryption-test", false, "explicit global encryption writes")
	f.BoolVar(&a.Verbose, "verbose", false, "print per-call technical details")
	f.BoolVar(&a.SelectHY, "test-hy", false, "test HY commands")
	f.BoolVar(&a.SelectC, "test-c", false, "test direct C interfaces")
	f.BoolVar(&a.SelectGo, "test-go", false, "test public Go interfaces")
	f.StringVar(&a.HY, "hy-smi", hy, "hy-smi path")
	f.StringVar(&a.CC, "cc", "cc", "C compiler")
	f.StringVar(&a.Go, "go", "go", "Go compiler")
	f.StringVar(&a.Output, "output", "", "new output directory")
	f.Float64Var(&a.Timeout, "timeout", 15, "per-call seconds")
	f.Float64Var(&a.GoTimeout, "go-timeout", 330, "Init seconds")
	f.Float64Var(&a.BuildTimeout, "build-timeout", 180, "probe build seconds")
	var tolerance float64
	f.Float64Var(&tolerance, "dynamic-tolerance", 0, "absolute tolerance")
	f.IntVar(&a.CUs, "cus", 8, "creation CU")
	f.IntVar(&a.Memory, "memory-mib", 1024, "creation MiB")
	f.IntVar(&a.UpdateCUs, "update-cus", -1, "-1 unchanged")
	f.IntVar(&a.UpdateMemory, "update-memory-mib", 0, "default twice creation")
	if err := f.Parse(argv); err != nil {
		return a, err
	}
	if f.NArg() != 0 {
		return a, errors.New("unexpected positional arguments")
	}
	hasUpdate := false
	f.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "device":
			a.HasDevice = true
		case "dynamic-tolerance":
			a.Tolerance = &tolerance
		case "update-memory-mib":
			hasUpdate = true
		}
	})
	if !hasUpdate {
		a.UpdateMemory = a.Memory * 2
	}
	if a.Write && !a.HasDevice {
		return a, errors.New("--write-test requires --device")
	}
	if a.All && !a.Write {
		return a, errors.New("--all requires --write-test")
	}
	if a.Write && (a.SelectHY || a.SelectC || a.SelectGo) {
		return a, errors.New("写入模式不支持分层参数；基础模式使用 HY 和 Go，--all 使用三层")
	}
	if a.Encryption && (!a.Write || !a.All) {
		return a, errors.New("--encryption-test requires --write-test --all")
	}
	if a.HasDevice && (a.Device < 0 || a.Device > math.MaxInt32) {
		return a, errors.New("--device must fit a nonnegative C int")
	}
	if a.CUs <= 0 || a.Memory <= 0 || a.UpdateCUs == 0 || a.UpdateCUs < -1 || a.UpdateMemory == 0 || a.UpdateMemory < -1 {
		return a, errors.New("resources must be positive, or -1 for update fields")
	}
	for _, n := range []int{a.CUs, a.Memory, a.UpdateCUs, a.UpdateMemory} {
		if n > math.MaxInt32 {
			return a, errors.New("resources must fit a C int")
		}
	}
	for _, n := range []float64{a.Timeout, a.GoTimeout, a.BuildTimeout} {
		if math.IsNaN(n) || math.IsInf(n, 0) || n <= 0 {
			return a, errors.New("timeouts must be positive and finite")
		}
	}
	if a.Tolerance != nil && (math.IsNaN(tolerance) || math.IsInf(tolerance, 0) || tolerance < 0) {
		return a, errors.New("tolerance must be finite and nonnegative")
	}
	return a, nil
}

func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path+".tmp", os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(append(b, '\n'))
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(path+".tmp", path)
}

type Verifier struct {
	args                               Args
	root, here, output, raw, configDir string
	ctx                                context.Context
	calls, checks                      []M
	meta, journal                      M
	owned                              map[int]M
	goService                          *GoService
	cBinary                            string
	sources                            map[int]map[string]M
	physicalRefs                       map[int]map[string]M
	lastGoList                         []M
	physicalIDs                        []int
	maximum                            M
	incomplete                         bool
	// Empty in production: all tool instances share /tmp device/global locks.
	lockDir string
	// Offline tests substitute only external calls; parsing and state transitions stay real.
	external func(layer, op string, id, cus, mem int) M
}

func newVerifier(ctx context.Context, a Args, root string) (*Verifier, error) {
	output := a.Output
	if output == "" {
		base := filepath.Join(root, "test-results/vhcu")
		if err := os.MkdirAll(base, 0755); err != nil {
			return nil, err
		}
		var err error
		output, err = os.MkdirTemp(base, time.Now().Format("20060102-150405")+"-")
		if err != nil {
			return nil, err
		}
	} else {
		var err error
		output, err = filepath.Abs(output)
		if err != nil {
			return nil, err
		}
		if err = os.MkdirAll(filepath.Dir(output), 0755); err != nil {
			return nil, err
		}
		if err = os.Mkdir(output, 0755); err != nil {
			return nil, err
		}
	}
	raw := filepath.Join(output, "raw")
	if err := os.Mkdir(raw, 0755); err != nil {
		return nil, err
	}
	mode := "read-only"
	if a.Write {
		mode = "write"
	}
	return &Verifier{args: a, root: root, here: filepath.Join(root, "samples/tests/vhcu"), output: output, raw: raw, configDir: "/etc/vdev", ctx: ctx,
		calls: []M{}, checks: []M{}, owned: map[int]M{}, sources: map[int]map[string]M{}, physicalRefs: map[int]map[string]M{},
		journal: M{"events": []M{}, "baseline": nil}, meta: M{"timestamp": time.Now().UTC().Format(time.RFC3339Nano), "project": root, "mode": mode, "hy_smi": a.HY, "runner": "Go " + runtime.Version(), "entrypoint": "verify.sh", "notes": []string{
			"No Python or jq runtime. HY may embed a different library implementation; missing fields are N/A.",
			"Go vHCU busy may be physical fallback or synthetic zero; configuration evidence is recorded.",
			"Tool locks do not exclude external schedulers; write mode requires an exclusively managed test card.",
		}}}, nil
}

func (v *Verifier) record(layer, op string, r M, id any) M {
	if (layer == "c" || layer == "go") && op == "vbusy" && r["status"] == "FAIL" && field(r["probe"], "ok") == false && field(r["probe"], "error") != nil {
		r["fallback_error"] = r["error"]
		if r["fallback_error"] == nil {
			r["fallback_error"] = field(r["probe"], "error")
		}
		r["status"], r["data"] = "PASS", M{"busy": 0}
		delete(r, "error")
	}
	r["call_id"] = fmt.Sprintf("CALL%04d", len(v.calls)+1)
	r["layer"], r["operation"], r["id"] = layer, op, id
	v.calls = append(v.calls, r)
	if !v.args.Verbose {
		return r
	}
	fmt.Printf("[%-4s] %-3s %s", r["status"], layer, op)
	if id != nil {
		fmt.Printf("[%v]", id)
	}
	if r["error"] != nil {
		fmt.Printf(": %.180s", text(r["error"]))
	}
	fmt.Println()
	return r
}
func (v *Verifier) note(name, status, reason string) {
	v.checks = append(v.checks, M{"name": name, "status": status, "reason": reason})
}
func (v *Verifier) compare(name string, values M, dynamic bool) M {
	if !v.args.Write {
		return v.compareRead(name, values, dynamic)
	}
	var tolerance *float64
	if dynamic {
		tolerance = v.args.Tolerance
	}
	r := compareValues(values, dynamic, tolerance)
	r["name"] = name
	r["call_count"] = len(v.calls)
	v.checks = append(v.checks, r)
	return r
}
func (v *Verifier) build() error {
	fmt.Fprintln(os.Stderr, "正在准备环境并编译所选检测程序...")
	v.collectEnvironment()
	bin := filepath.Join(v.output, "bin")
	if err := os.Mkdir(bin, 0755); err != nil {
		return err
	}
	include := filepath.Join(v.root, "pkg/dcgm/include")
	if v.layerEnabled("c") || v.layerEnabled("go") {
		for _, name := range []string{"dmi_virtual.h", "rocm_smi.h"} {
			if b, err := os.ReadFile(filepath.Join(include, name)); err == nil {
				v.meta[name+"_sha256"] = fmt.Sprintf("%x", sha256.Sum256(b))
			}
		}
	}
	libs := M{}
	if v.layerEnabled("c") || v.layerEnabled("go") {
		for _, name := range []string{"libhydmi.so", "librocm_smi64.so"} {
			path := filepath.Join("/opt/hyhal/lib", name)
			resolved, _ := filepath.EvalSymlinks(path)
			_, err := os.Stat(path)
			libs[name] = M{"realpath": resolved, "exists": err == nil}
		}
	}
	v.meta["libraries"] = libs
	cpath := filepath.Join(bin, "c_probe")
	gpath := filepath.Join(bin, "go_probe")
	if v.layerEnabled("c") {
		r := runProcess(v.ctx, []string{v.args.CC, "-std=c11", "-Wall", "-Wextra", "-I" + include, filepath.Join(v.here, "c_probe.c"), "-L/opt/hyhal/lib", "-Wl,-rpath,/opt/hyhal/lib", "-lhydmi", "-lrocm_smi64", "-o", cpath}, v.raw, "build-c", v.args.BuildTimeout, nil, "")
		v.record("c", "build", r, nil)
		if ok(r) {
			v.cBinary = cpath
		}
	}
	if v.layerEnabled("go") {
		env := append(os.Environ(), "CGO_ENABLED=1")
		r := runProcess(v.ctx, []string{v.args.Go, "build", "-o", gpath, filepath.Join(v.here, "go_probe/main.go")}, v.raw, "build-go", v.args.BuildTimeout, env, v.root)
		v.record("go", "build", r, nil)
		if ok(r) {
			service, err := startGo(v.ctx, gpath, v.raw)
			if err != nil {
				v.record("go", "Init", M{"status": "FAIL", "error": err.Error()}, nil)
			} else {
				v.goService = service
				fmt.Fprintf(os.Stderr, "正在初始化 Go 接口（最多等待 %g 秒）...\n", v.args.GoTimeout)
				r = service.receive(v.ctx, "go-init", v.args.GoTimeout)
				v.record("go", "Init", r, nil)
				if !ok(r) {
					service.stop()
				}
			}
		}
	}
	for _, pair := range [][2]string{{"c", cpath}, {"go", gpath}} {
		if _, err := os.Stat(pair[1]); err == nil {
			dependencies := runProcess(v.ctx, []string{"ldd", pair[1]}, v.raw, pair[0]+"-dependencies", 10, nil, "")
			v.meta[pair[0]+"_probe_dependencies"] = dependencies
			v.meta[pair[0]+"_runtime_libraries"] = runtimeLibraries(dependencies)
		}
	}
	if v.layerEnabled("hy") {
		v.meta["hy_smi_dependencies"] = runProcess(v.ctx, []string{"ldd", v.args.HY}, v.raw, "hy-dependencies", 10, nil, "")
	}
	return v.ctx.Err()
}
func (v *Verifier) run() (err error) {
	defer func() {
		if v.goService != nil {
			v.record("go", "ShutDown", v.goService.close(v.args.Timeout), nil)
		}
	}()
	if err = v.build(); err != nil {
		return err
	}
	if !v.args.Write || v.args.All {
		fmt.Fprintln(os.Stderr, "正在检查所选命令、接口及对应结果...")
		if err = v.readonly(); err != nil {
			return err
		}
	}
	if v.args.Write {
		fmt.Fprintln(os.Stderr, "正在执行临时虚拟卡写入测试...")
		return v.writeTests()
	}
	return nil
}
func (v *Verifier) saveReports() (int, error) {
	v.assignIssues()
	all := append(append([]M{}, v.calls...), v.checks...)
	verified, verifiedTwo := 0, 0
	failed, partial, buildFailed := false, false, false
	for _, r := range all {
		if r["status"] == "FAIL" {
			failed = true
		}
		if (r["status"] == "WARN" || r["status"] == "SKIP" || r["status"] == "N/A") && r["scope"] != "single" {
			partial = true
		}
		if r["operation"] == "build" && !ok(r) {
			buildFailed = true
		}
	}
	for _, r := range v.checks {
		if ok(r) && r["values"] != nil {
			if r["scope"] == "two-way" {
				verifiedTwo++
			} else if r["scope"] != "single" {
				verified++
			}
		}
	}
	completed := false
	for _, r := range v.calls {
		if ok(r) && r["operation"] != "build" && r["operation"] != "Init" && r["operation"] != "ShutDown" && r["operation"] != "help" && r["operation"] != "version" {
			completed = true
		}
	}
	overall := "PASS"
	switch {
	case failed:
		overall = "FAIL"
	case v.incomplete || !completed:
		overall = "INCOMPLETE"
	case partial:
		overall = "PARTIAL"
	}
	var journal any
	if v.args.Write {
		journal = v.journal
	}
	failures := v.failureDetails()
	exitCode := 0
	if buildFailed || overall == "INCOMPLETE" {
		exitCode = 2
	} else if failed {
		exitCode = 1
	}
	if v.ctx.Err() != nil {
		exitCode = 130
	}
	summary := v.consoleText(overall, verified, failures, exitCode)
	tables := v.executionTable() + "\n" + v.comparisonTable()
	footer := v.consoleFooter(exitCode)
	summary = strings.TrimSuffix(summary, footer) + "\n" + tables + "\n" + footer
	details := v.summaryText(overall, verified, failures)
	report := M{"schema_version": 1, "scope": "vhcu", "overall": overall, "selected_layers": v.args.selectedLayers(), "verified_three_way_fields": verified, "verified_two_way_fields": verifiedTwo, "summary": v.statusCounts(), "failures": failures, "metadata": v.meta, "calls": v.calls, "checks": v.checks, "journal": journal}
	if err := writeJSON(filepath.Join(v.output, "report.json"), report); err != nil {
		return 2, err
	}
	if err := os.WriteFile(filepath.Join(v.output, "summary.txt"), []byte(summary), 0644); err != nil {
		return 2, err
	}
	var b strings.Builder
	b.WriteString("# vHCU 分层验证报告\n\n## 快速结果\n\n```text\n" + summary + "```\n\n")
	b.WriteString("## 执行统计与失败详情\n\n```text\n" + details + "```\n\n")
	fmt.Fprintf(&b, "- Overall: **%s**\n- 所选层：%s\n- 完成三方数值比对的字段数：%d\n- 完成两方数值比对的字段数：%d\n- 模式：%s\n- 入口：verify.sh；运行链路无 Python / jq 依赖。\n- 静态字段严格比较；动态差异默认 WARN；必要结果缺失时无法比较；SKIP 不代表通过。\n\n## 接口执行明细\n\n| 调用 ID | 问题编号 | 层 | 操作 | ID | 状态 | 耗时(s) | 错误 |\n|---|---|---|---|---|---|---|---|\n", overall, strings.Join(v.args.selectedLayers(), "/"), verified, verifiedTwo, v.meta["mode"])
	cell := func(x any) string {
		s := strings.ReplaceAll(strings.ReplaceAll(text(x), "|", "\\|"), "\n", " ")
		r := []rune(s)
		if len(r) > 500 {
			s = string(r[:500])
		}
		return s
	}
	for _, r := range v.calls {
		fmt.Fprintf(&b, "| %s | %s | %s | %s | %s | %s | %s | %s |\n", cell(r["call_id"]), cell(r["issue_id"]), cell(r["layer"]), cell(r["operation"]), cell(r["id"]), cell(r["status"]), cell(r["elapsed_s"]), cell(r["error"]))
	}
	b.WriteString("\n## 一致性及覆盖\n\n| 项目 | 状态 | HY | C | Go | 说明 |\n|---|---|---|---|---|---|\n")
	for _, r := range v.checks {
		values := object(r["values"])
		show := func(k string) string {
			if values[k] == nil {
				return "N/A"
			}
			return cell(values[k])
		}
		fmt.Fprintf(&b, "| %s | %s | %s | %s | %s | %s |\n", cell(r["name"]), cell(r["status"]), show("hy"), show("c"), show("go"), cell(r["reason"]))
	}
	b.WriteString(v.evidenceMarkdown())
	meta, _ := json.MarshalIndent(v.meta, "", "  ")
	fmt.Fprintf(&b, "\n## 元数据\n\n```json\n%s\n```\n\n完整 stdout/stderr、C 状态码与 Go error 见 report.json 和 raw/。\n写入不确定时以 journal.json 为恢复线索，不要直接执行全卡销毁。\n", meta)
	if err := os.WriteFile(filepath.Join(v.output, "report.md"), []byte(b.String()), 0644); err != nil {
		return 2, err
	}
	fmt.Printf("\n%s", summary)
	if v.args.Verbose {
		fmt.Printf("\n%s", details)
	}
	return exitCode, nil
}
func main() { os.Exit(mainExit()) }
func mainExit() int {
	a, err := arguments(os.Args[1:])
	if err != nil {
		fmt.Fprintln(os.Stderr, "参数错误：", err, "（用 verify.sh --help 查看用法）\n退出码：2（参数错误）")
		return 2
	}
	if path, lookupErr := exec.LookPath(a.Go); lookupErr == nil {
		if path, err = filepath.Abs(path); err == nil {
			a.Go = path
		}
	}
	root := os.Getenv("VHCU_VERIFY_ROOT")
	if root == "" {
		fmt.Fprintln(os.Stderr, "请通过 verify.sh 启动，以定位项目源码。\n退出码：2（启动失败）")
		return 2
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	v, err := newVerifier(ctx, a, root)
	if err != nil {
		fmt.Fprintln(os.Stderr, "启动失败：", err, "\n退出码：2（启动失败）")
		return 2
	}
	fmt.Fprintf(os.Stderr, "vHCU 自测（%s；%s）\n", modeLabel(a.Write), strings.Join(a.selectedLayers(), "+"))
	if err = v.run(); err != nil {
		v.note("runner", "FAIL", err.Error())
	}
	code, err := v.saveReports()
	if err != nil {
		code = 2
		if ctx.Err() != nil {
			code = 130
		}
		fmt.Fprintf(os.Stderr, "报告写入失败：%v\n退出码：%d\n", err, code)
		return code
	}
	return code
}
