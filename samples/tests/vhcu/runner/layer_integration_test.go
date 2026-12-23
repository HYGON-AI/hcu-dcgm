// Copyright (c) 2026 Hygon Information Technology Co., Ltd.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLayerFlagsRejectPartialWriteBeforeCalls(t *testing.T) {
	if _, err := arguments([]string{"--all"}); err == nil {
		t.Fatal("--all without --write-test must fail")
	}
	for _, args := range [][]string{{"--test-hy"}, {"--test-c"}, {"--test-go"}, {"--test-c", "--test-go"}} {
		if _, err := arguments(args); err != nil {
			t.Fatalf("read-only selection rejected: %v", err)
		}
		if _, err := arguments(append(args, "--write-test", "--device", "0")); err == nil {
			t.Fatal("partial write selection must fail before starting")
		}
	}
	if _, err := arguments([]string{"--write-test", "--all", "--device", "0"}); err != nil {
		t.Fatal(err)
	}
}

func TestHYOnlyBuildDoesNotRequireProjectHeadersOrCCompiler(t *testing.T) {
	a, err := arguments([]string{"--test-hy", "--cc", "/nonexistent/vhcu-c-compiler", "--output", filepath.Join(t.TempDir(), "report")})
	if err != nil {
		t.Fatal(err)
	}
	v, err := newVerifier(context.Background(), a, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := v.build(); err != nil {
		t.Fatalf("HY-only must not require C/Go probe inputs: %v", err)
	}
	if len(v.calls) != 0 || v.goService != nil || v.cBinary != "" {
		t.Fatal("unselected probes were started", v.calls)
	}
	entries, _ := os.ReadDir(v.raw)
	for _, entry := range entries {
		if strings.Contains(entry.Name(), "build-") || strings.Contains(entry.Name(), "cc_version") {
			t.Fatal("unselected compiler executed", entry.Name())
		}
	}
}

func TestIssueReferencesPreserveRawFailures(t *testing.T) {
	h := fakeVerifier(t, "")
	for _, layer := range []string{"c", "go"} {
		errText := "Failed to query virtual device information."
		if layer == "go" {
			errText = "Error dmiGetVDevBusyPercent: " + errText
		}
		h.v.record(layer, "vbusy", M{"status": "FAIL", "error": errText}, 1)
	}
	h.v.record("go", "vbusy", M{"status": "FAIL", "error": "timeout"}, 1)
	h.v.assignIssues()
	failed := h.v.failureDetails()
	if len(failed) != 3 || failed[0]["issue_id"] != "E001" || failed[1]["issue_id"] != "E001" || failed[2]["issue_id"] != "E002" {
		t.Fatal("same cause must share a reference and different errors stay separate", failed)
	}
	if failed[0]["call_id"] == nil || failed[0]["call_id"] == failed[1]["call_id"] {
		t.Fatal("each original call still needs its own identity", failed)
	}
}

func TestBusyEvidenceDoesNotClaimSamplingAfterFailedQuery(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "vdev7.conf"), []byte("cu_count: 8\ndevice_id: 0\n"), 0600); err != nil {
		t.Fatal(err)
	}
	v := &Verifier{configDir: dir}
	v.busyEvidence(7, M{"status": "FAIL", "error": "Failed to query virtual device information."})
	if len(v.checks) != 1 || v.checks[0]["status"] != "SKIP" || !strings.Contains(text(v.checks[0]["reason"]), "sampling cannot be confirmed") {
		t.Fatalf("failed utilisation query was counted as sampling evidence: %v", v.checks)
	}
	v.busyEvidence(7, M{"status": "PASS", "data": M{"busy": 0}})
	if len(v.checks) != 2 || v.checks[1]["status"] != "PASS" {
		t.Fatalf("successful zero utilisation query lost valid configuration evidence: %v", v.checks)
	}
}
