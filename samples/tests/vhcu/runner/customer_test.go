// Copyright (c) 2026 Hygon Information Technology Co., Ltd.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestCustomerLayout(t *testing.T) {
	root := t.TempDir()
	a, err := arguments(nil)
	if err != nil {
		t.Fatal(err)
	}
	v, err := newVerifier(context.Background(), a, root)
	if err != nil {
		t.Fatal(err)
	}
	if v.here != filepath.Join(root, "samples/tests/vhcu") {
		t.Fatalf("tool must resolve tracked customer sources: %s", v.here)
	}
	if filepath.Dir(v.output) != filepath.Join(root, "test-results/vhcu") {
		t.Fatalf("unexpected default report directory: %s", v.output)
	}
}

func TestCustomerFailureSummary(t *testing.T) {
	h := fakeVerifier(t, "")
	v := h.v
	v.calls = []M{
		{"layer": "c", "operation": "vbusy", "id": 1, "status": "FAIL", "error": "Failed to query virtual device information.", "probe": M{"code": 12}, "stdout_file": filepath.Join(v.raw, "c.stdout.txt"), "stderr_file": filepath.Join(v.raw, "c.stderr.txt")},
		{"layer": "go", "operation": "vbusy", "id": 1, "status": "FAIL", "error": "Error dmiGetVDevBusyPercent: Failed to query virtual device information."},
		{"layer": "hy", "operation": "vbusy", "id": 1, "status": "N/A", "error": "field absent"},
	}
	v.compare("physical.count", M{"hy": 2, "c": 2, "go": 2}, false)
	code, err := v.saveReports()
	if err != nil || code != 1 {
		t.Fatal(code, err)
	}
	var report M
	b, _ := os.ReadFile(filepath.Join(v.output, "report.json"))
	if err = decode(string(b), &report); err != nil {
		t.Fatal(err)
	}
	if !equal(report["schema_version"], 1) || report["scope"] != "vhcu" {
		t.Fatalf("missing stable report scope/version: %v", report)
	}
	failed := records(report["failures"])
	if len(failed) != 2 {
		t.Fatalf("want only two real failures, got %v", failed)
	}
	if failed[0]["c_api"] != "dmiGetVDevBusyPercent" || !equal(failed[0]["code"], 12) || failed[1]["go_api"] != "VDevBusyPercent" || failed[1]["code"] != nil {
		t.Fatal(failed)
	}
	for _, file := range []string{"report.md"} {
		b, err = os.ReadFile(filepath.Join(v.output, file))
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"dmiGetVDevBusyPercent", "12", "c.stdout.txt"} {
			if !strings.Contains(string(b), want) {
				t.Fatalf("%s missing %q", file, want)
			}
		}
	}
}

func TestCustomerSummaryIncludesComparisonFailures(t *testing.T) {
	h := fakeVerifier(t, "")
	h.v.compare("vinfo[1].cus", M{"hy": 8, "c": 8, "go": 4}, false)
	if code, err := h.v.saveReports(); err != nil || code != 1 {
		t.Fatal(code, err)
	}
	b, err := os.ReadFile(filepath.Join(h.v.output, "summary.txt"))
	if err != nil || !strings.Contains(string(b), "虚拟卡 1") || !strings.Contains(string(b), "计算单元数比对不一致") {
		t.Fatal(string(b), err)
	}
}

func TestCustomerShellForwardsArgumentsAndExit(t *testing.T) {
	tool, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	root, err := filepath.Abs("../../../..")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	compiler := filepath.Join(dir, "compiler with spaces")
	body := `#!/bin/sh
while [ "$#" -gt 0 ]; do
 if [ "$1" = -o ]; then shift; out=$1; break; fi
 shift
done
cat > "$out" <<'RUNNER'
#!/bin/sh
printf '%s\n' "$VHCU_VERIFY_ROOT" "$VHCU_VERIFY_HOME" "$@"
exit 7
RUNNER
chmod +x "$out"
`
	if err = os.WriteFile(compiler, []byte(body), 0700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sh", filepath.Join(tool, "verify.sh"), "--go", compiler, "--device", "0", "--output", filepath.Join(dir, "report with spaces"))
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	exit, ok := err.(*exec.ExitError)
	if !ok || exit.ExitCode() != 7 {
		t.Fatal(string(out), err)
	}
	want := strings.Join([]string{root, tool, "--go", compiler, "--device", "0", "--output", filepath.Join(dir, "report with spaces"), ""}, "\n")
	if string(out) != want {
		t.Fatalf("root/argv changed:\ngot %q\nwant %q", out, want)
	}
}

func TestActualLibraryFingerprints(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "libhydmi.so.1")
	contents := []byte("driver implementation A")
	if err := os.WriteFile(path, contents, 0600); err != nil {
		t.Fatal(err)
	}
	resolved := runtimeLibraries(M{"stdout": "libhydmi.so.1 => " + path + " (0x1234)\nlibrocm_smi64.so => not found\n"})
	got := object(resolved["libhydmi.so.1"])
	if got["available"] != true || got["sha256"] != fmt.Sprintf("%x", sha256.Sum256(contents)) || resolved["librocm_smi64.so"] != nil {
		t.Fatal(resolved)
	}
	if fileFingerprint(filepath.Join(dir, "missing"))["available"] != false {
		t.Fatal("missing library reported present")
	}
}

func TestOfflineFixturesDoNotShareProductionLocks(t *testing.T) {
	h := fakeVerifier(t, "")
	// A fake card ID keeps this regression independent of actual hardware locks.
	h.v.args.Device = 100000 + os.Getpid()
	name := fmt.Sprintf("device-%d", h.v.args.Device)
	unlock, err := exclusiveLock(name)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	if another, err := exclusiveLock(name); err == nil {
		another()
		t.Fatal("production lock did not exclude a second writer")
	}
	if err := h.v.writeTests(); err != nil {
		t.Fatalf("offline fixture must use its own real file locks: %v", err)
	}
}
