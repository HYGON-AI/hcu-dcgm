// Copyright (c) 2026 Hygon Information Technology Co., Ltd.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestParseHY(t *testing.T) {
	text := "\x1b[32mVirtual Device 37:\x1b[0m\n Physical Device: 1\n Compute Units: 8\n Global Memory: 1073741824\n Usage Memory: 0\n Container ID: 18446744073709551615\n"
	data, err := parseHY("vinfo", text)
	if err != nil || !equal(field(data, "id"), 37) || !equal(field(data, "container_id"), uint64(18446744073709551615)) {
		t.Fatalf("%v %v", data, err)
	}
	for _, text := range []string{"", "unknown output", "Error: runtime not initialized", "Virtual Device 0:\n Compute Units: 8"} {
		if _, err := parseHY("vlist", text); err == nil {
			t.Fatalf("accepted %q", text)
		}
	}
	if data, err := parseHY("vlist", "No virtual devices"); err != nil || len(records(data)) != 0 {
		t.Fatal(data, err)
	}
	if _, err := parseHY("remaining", "Device 0:\n Remaining Compute Units: 8\n Remaining Memories: 1024"); err != nil {
		t.Fatal(err)
	}
}

type fakeDevice struct {
	v             *Verifier
	world         map[int]M
	next, creates int
	encryption    bool
	fault         string
}

func clone(m M) M {
	out := M{}
	for k, x := range m {
		out[k] = x
	}
	return out
}
func fakeVerifier(t *testing.T, fault string) *fakeDevice {
	t.Helper()
	a, err := arguments([]string{"--write-test", "--device", "2", "--output", filepath.Join(t.TempDir(), "report")})
	if err != nil {
		t.Fatal(err)
	}
	v, err := newVerifier(context.Background(), a, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	v.configDir = t.TempDir()
	v.lockDir = t.TempDir()
	v.args.All = true
	h := &fakeDevice{v: v, world: map[int]M{7: {"id": 7, "physical_id": 1, "cus": 8, "memory_total": 1073741824}}, next: 37, fault: fault}
	v.external = h.call
	return h
}
func (h *fakeDevice) call(layer, op string, id, cus, mem int) M {
	data := any(M{})
	status := "PASS"
	switch op {
	case "vlist":
		list := []M{}
		for _, key := range sortedIDs(h.world) {
			list = append(list, clone(h.world[key]))
		}
		data = list
	case "vcount":
		data = M{"count": len(h.world)}
	case "vinfo":
		if h.world[id] == nil {
			status = "FAIL"
		} else {
			data = clone(h.world[id])
			if h.fault == "wrong-hy-id" && layer == "hy" {
				data.(M)["id"] = 999
			}
		}
	case "pbusy", "vbusy":
		data = M{"busy": 0}
	case "remaining":
		data = M{"remaining_cus": 120, "remaining_memory": int64(68702699520)}
	case "max":
		data = M{"count": 4}
	case "bdf":
		data = M{"bdf": "0000:00:07.0"}
	case "create":
		h.creates++
		created := []int{}
		n := 1
		if h.fault == "ambiguous-create" {
			n = 2
		}
		for i := 0; i < n; i++ {
			vid := h.next
			h.next++
			h.world[vid] = M{"id": vid, "physical_id": id, "cus": cus, "memory_total": int64(mem) * 1048576}
			created = append(created, vid)
		}
		if layer == "go" {
			if h.fault == "wrong-create-return" {
				created = []int{999}
			}
			data = M{"ids": created}
		}
		if h.fault == "failed-create" {
			status = "FAIL"
		}
	case "update":
		if h.fault != "ignored-update" {
			if cus != -1 {
				h.world[id]["cus"] = cus
			}
			if mem != -1 {
				h.world[id]["memory_total"] = int64(mem) * 1048576
			}
		}
		if h.fault == "failed-update" {
			status = "FAIL"
		}
		if h.fault == "foreign-batch" && h.creates == 2 {
			h.world[999] = M{"id": 999, "physical_id": 2, "cus": 2, "memory_total": 1048576}
		}
	case "destroy":
		delete(h.world, id)
	case "destroy_all":
		for key, x := range h.world {
			if equal(x["physical_id"], id) {
				delete(h.world, key)
			}
		}
	case "encrypt":
		if h.fault != "ignored-encryption" {
			h.encryption = id != 0
		}
	case "encryption":
		data = M{"enabled": h.encryption}
	}
	return M{"status": status, "data": data}
}

func TestFullWriteLifecycle(t *testing.T) {
	h := fakeVerifier(t, "")
	h.v.args.All = true
	if err := h.v.writeTests(); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(sortedIDs(h.world), []int{7}) || len(h.v.owned) != 0 {
		t.Fatal(h.world, h.v.owned)
	}
	for _, layer := range []string{"hy", "go"} {
		for _, op := range []string{"create", "update", "destroy", "destroy_all"} {
			found := false
			for _, r := range h.v.calls {
				found = found || (r["layer"] == layer && r["operation"] == op)
			}
			if !found {
				t.Fatal("missing", layer, op)
			}
		}
	}
	for _, r := range h.v.checks {
		if r["status"] == "FAIL" {
			t.Fatal(r)
		}
	}
	for _, call := range h.v.calls {
		if call["layer"] == "c" && (call["operation"] == "create" || call["operation"] == "update" || call["operation"] == "destroy" || call["operation"] == "destroy_all") {
			t.Fatalf("unexpected direct C write: %v", call)
		}
	}
	if _, err := os.Stat(filepath.Join(h.v.output, "journal.json")); err != nil {
		t.Fatal(err)
	}
}

func TestBasicWriteUsesHYAndGoOnly(t *testing.T) {
	h := fakeVerifier(t, "")
	h.v.args.All = false
	if err := h.v.writeTests(); err != nil {
		t.Fatal(err)
	}
	for _, layer := range []string{"hy", "go"} {
		for _, op := range []string{"create", "update", "destroy"} {
			found := false
			for _, call := range h.v.calls {
				found = found || (call["layer"] == layer && call["operation"] == op)
			}
			if !found {
				t.Fatalf("missing %s %s", layer, op)
			}
		}
	}
	for _, call := range h.v.calls {
		if call["layer"] == "c" || call["operation"] == "cycle" || call["operation"] == "destroy_all" {
			t.Fatalf("unexpected basic write operation: %v", call)
		}
	}
}

func TestBasicWriteRefusesUnsafeBaseline(t *testing.T) {
	for _, scenario := range []string{"count-mismatch", "occupied-card", "config-read-error"} {
		t.Run(scenario, func(t *testing.T) {
			h := fakeVerifier(t, "")
			h.v.args.All = false
			if scenario == "occupied-card" {
				h.world[7]["physical_id"] = 2
			}
			if scenario == "config-read-error" {
				file := filepath.Join(t.TempDir(), "not-a-directory")
				if err := os.WriteFile(file, []byte("x"), 0600); err != nil {
					t.Fatal(err)
				}
				h.v.configDir = file
			}
			h.v.external = func(layer, op string, id, cus, mem int) M {
				r := h.call(layer, op, id, cus, mem)
				if scenario == "count-mismatch" && layer == "go" && op == "vcount" {
					r["data"] = M{"count": 99}
				}
				return r
			}
			if err := h.v.writeTests(); err == nil {
				t.Fatal("unsafe baseline accepted")
			}
			if h.creates != 0 {
				t.Fatal("created device despite unsafe baseline")
			}
		})
	}
}
func TestIgnoredUpdateIsFailureAndCleansOwnDevice(t *testing.T) {
	h := fakeVerifier(t, "ignored-update")
	if err := h.v.writeTests(); err == nil {
		t.Fatal("ignored update passed")
	}
	if !reflect.DeepEqual(sortedIDs(h.world), []int{7}) {
		t.Fatal(h.world)
	}
}
func TestUncertainCreationNeverDeletes(t *testing.T) {
	for _, fault := range []string{"failed-create", "ambiguous-create"} {
		t.Run(fault, func(t *testing.T) {
			h := fakeVerifier(t, fault)
			if err := h.v.writeTests(); err == nil {
				t.Fatal("expected failure")
			}
			if len(h.world) <= 1 || len(h.v.owned) != 0 {
				t.Fatal(h.world, h.v.owned)
			}
			for _, r := range h.v.calls {
				if r["operation"] == "destroy" || r["operation"] == "destroy_all" {
					t.Fatal("deleted ambiguous device", r)
				}
			}
		})
	}
}
func TestFailedUpdateCannotBeAutomaticallyDeleted(t *testing.T) {
	for _, all := range []bool{false, true} {
		h := fakeVerifier(t, "failed-update")
		h.v.args.All = all
		if err := h.v.writeTests(); err == nil {
			t.Fatal("failed update passed")
		}
		if len(h.world) != 2 || len(h.v.owned) != 1 {
			t.Fatal(h.world, h.v.owned)
		}
	}
}
func TestWrongGoCreationIDFails(t *testing.T) {
	h := fakeVerifier(t, "wrong-create-return")
	if err := h.v.writeTests(); err == nil {
		t.Fatal("wrong ID passed")
	}
	if !reflect.DeepEqual(sortedIDs(h.world), []int{7}) {
		t.Fatal(h.world)
	}
}
func TestBatchDeleteRefusesForeignDevice(t *testing.T) {
	h := fakeVerifier(t, "foreign-batch")
	h.v.args.All = true
	if err := h.v.writeTests(); err == nil {
		t.Fatal("foreign device accepted")
	}
	if h.world[999] == nil || h.world[7] == nil || len(h.world) != 2 {
		t.Fatal(h.world)
	}
	for _, r := range h.v.calls {
		if r["operation"] == "destroy_all" {
			t.Fatal("batch deletion called", r)
		}
	}
}
func TestChangedOwnershipRefusesAllMutations(t *testing.T) {
	for _, op := range []string{"update", "cycle", "destroy", "destroy_all"} {
		t.Run(op, func(t *testing.T) {
			h := fakeVerifier(t, "")
			h.v.owned[7] = M{"fingerprint": M{"physical_id": 2, "cus": 8, "memory_total": 1073741824}, "config_token": nil, "uncertain": false}
			if _, err := h.v.mutate("c", op, 7, 8, 2); err == nil {
				t.Fatal("changed identity accepted")
			}
			h.v.cleanup()
			if h.world[7] == nil {
				t.Fatal("changed device deleted")
			}
		})
	}
}
func TestChangedConfigTokenRefusesMutation(t *testing.T) {
	h := fakeVerifier(t, "")
	path := filepath.Join(h.v.configDir, "vdev7.conf")
	if err := os.WriteFile(path, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	token, err := h.v.configToken(7)
	if err != nil {
		t.Fatal(err)
	}
	h.v.owned[7] = M{"fingerprint": clone(h.world[7]), "config_token": token, "uncertain": false}
	replacement := path + ".new"
	os.WriteFile(replacement, []byte("replacement"), 0600)
	os.Rename(replacement, path)
	if _, err := h.v.mutate("c", "destroy", 7, 0, 0); err == nil {
		t.Fatal("replaced config accepted")
	}
	if h.world[7] == nil {
		t.Fatal("device deleted")
	}
}
func TestSnapshotSparseIDsAndIdentity(t *testing.T) {
	h := fakeVerifier(t, "")
	h.world[1007] = M{"id": 1007, "physical_id": 2, "cus": 8, "memory_total": 1073741824}
	snapshot, complete := h.v.snapshot("sparse")
	if !complete || len(snapshot) != 2 || snapshot[1007] == nil {
		t.Fatal(snapshot, complete)
	}
	h.fault = "wrong-hy-id"
	if _, complete = h.v.snapshot("wrong-id"); complete {
		t.Fatal("mismatched identity accepted")
	}
}
func TestCommonFailuresAreNotEmptySuccess(t *testing.T) {
	h := fakeVerifier(t, "")
	h.v.external = func(layer, op string, id, cus, mem int) M { return M{"status": "FAIL", "error": "not initialized"} }
	if _, complete := h.v.snapshot("fail"); complete {
		t.Fatal("failed snapshot passed")
	}
	code, err := h.v.saveReports()
	if err != nil || code != 1 {
		t.Fatal(code, err)
	}
	var report M
	b, _ := os.ReadFile(filepath.Join(h.v.output, "report.json"))
	decode(string(b), &report)
	if !equal(report["verified_three_way_fields"], 0) {
		t.Fatal(report)
	}
}
func TestBlankCLIListNeedsZeroCorroboration(t *testing.T) {
	for _, zero := range []bool{true, false} {
		t.Run(fmt.Sprint(zero), func(t *testing.T) {
			h := fakeVerifier(t, "")
			h.world = map[int]M{}
			real := h.v.external
			h.v.external = func(layer, op string, id, cus, mem int) M {
				if layer == "hy" && op == "vlist" {
					return M{"status": "FAIL", "returncode": 0, "stdout": "", "stderr": ""}
				}
				if !zero && op == "vcount" {
					return M{"status": "FAIL"}
				}
				return real(layer, op, id, cus, mem)
			}
			if _, complete := h.v.snapshot("blank"); complete != zero {
				t.Fatal(complete, zero)
			}
		})
	}
}
func TestIgnoredEncryptionAndGlobalRestore(t *testing.T) {
	for _, fault := range []string{"", "ignored-encryption"} {
		t.Run(fault, func(t *testing.T) {
			h := fakeVerifier(t, fault)
			err := h.v.encryptionTests()
			if (err != nil) != (fault != "") {
				t.Fatal(err)
			}
			if h.encryption {
				t.Fatal("encryption not restored")
			}
		})
	}
}
func TestJSONFramePreservesCStatusCode(t *testing.T) {
	r := decodeProbe(M{"status": "FAIL", "stdout": "log\nVHCU_JSON:{\"ok\":false,\"code\":13,\"error\":\"uninitialized\",\"data\":null}\n"})
	if r["status"] != "FAIL" || !equal(field(r["probe"], "code"), 13) {
		t.Fatal(r)
	}
}
func TestGoWorkerCrashSkipsLaterAPIs(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "worker")
	os.WriteFile(script, []byte("#!/bin/sh\nprintf 'VHCU_JSON:{\"ok\":true,\"data\":{}}\\n'\nread request\nexit 7\n"), 0700)
	s, err := startGo(context.Background(), script, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.close(.5)
	if r := s.receive(context.Background(), "init", 1); !ok(r) {
		t.Fatal(r)
	}
	if r := s.call(context.Background(), "count", 0, 0, 0, "count", 1); r["status"] != "FAIL" {
		t.Fatal(r)
	}
	if r := s.call(context.Background(), "count", 0, 0, 0, "later", 1); r["status"] != "SKIP" {
		t.Fatal(r)
	}
}
func TestGoWorkerInterruptedAfterSendIsReaped(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "worker")
	sent, late := filepath.Join(dir, "sent"), filepath.Join(dir, "late")
	body := "#!/bin/sh\nprintf 'VHCU_JSON:{\"ok\":true,\"data\":{}}\\n'\nread request\ntouch '" + sent + "'\nsleep .3\ntouch '" + late + "'\n"
	os.WriteFile(script, []byte(body), 0700)
	s, err := startGo(context.Background(), script, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.close(.5)
	if r := s.receive(context.Background(), "init", 1); !ok(r) {
		t.Fatal(r)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		for i := 0; i < 1000; i++ {
			if _, err := os.Stat(sent); err == nil {
				cancel()
				return
			}
			time.Sleep(time.Millisecond)
		}
	}()
	r := s.call(ctx, "create", 0, 8, 1024, "create", 2)
	if r["status"] != "FAIL" || !strings.Contains(text(r["error"]), "interrupted") {
		t.Fatal(r)
	}
	select {
	case <-s.done:
	default:
		t.Fatal("worker not reaped")
	}
	time.Sleep(350 * time.Millisecond)
	if _, err := os.Stat(late); !os.IsNotExist(err) {
		t.Fatal("orphaned writer ran", err)
	}
}

func TestDefaultReadonlyNeverMutates(t *testing.T) {
	h := fakeVerifier(t, "")
	h.v.args.Write = false
	if err := h.v.readonly(); err != nil {
		t.Fatal(err)
	}
	for _, r := range h.v.calls {
		switch r["operation"] {
		case "create", "update", "destroy", "destroy_all", "encrypt", "cycle":
			t.Fatal("readonly mode attempted mutation", r)
		}
	}
}

func TestComparisons(t *testing.T) {
	tolerance := 1.0
	for _, tt := range []struct {
		values    M
		dynamic   bool
		tolerance *float64
		want      string
	}{
		{M{"hy": 8, "c": 8, "go": 8}, false, nil, "PASS"},
		{M{"hy": 8, "c": 8, "go": 9}, false, nil, "FAIL"},
		{M{"hy": 8, "c": 8}, false, nil, "N/A"},
		{M{}, false, nil, "N/A"},
		{M{"hy": 8, "c": 8, "go": 9}, true, nil, "WARN"},
		{M{"hy": "unknown", "c": "unavailable", "go": "n/a"}, true, &tolerance, "FAIL"},
	} {
		if got := compareValues(tt.values, tt.dynamic, tt.tolerance)["status"]; got != tt.want {
			t.Fatal(got, tt.want)
		}
	}
}

func TestClaimCreated(t *testing.T) {
	expected := M{"id": 37, "physical_id": 1, "cus": 8, "memory_total": 1048576}
	id, err := claimCreated(map[int]M{}, map[int]M{37: expected}, 1, 8, 1)
	if err != nil || id != 37 {
		t.Fatal(id, err)
	}
	if _, err = claimCreated(map[int]M{}, map[int]M{37: expected, 38: expected}, 1, 8, 1); err == nil {
		t.Fatal("ambiguous ownership accepted")
	}
	if _, err = claimCreated(map[int]M{}, map[int]M{37: expected}, 1, 9, 1); err == nil {
		t.Fatal("wrong resources accepted")
	}
}

func TestArguments(t *testing.T) {
	for _, a := range [][]string{{"--write-test"}, {"--encryption-test"}, {"--device", "-1"}, {"--timeout", "NaN"}, {"--cus", "2147483648"}, {"--update-cus", "0"}, {"--device", "0", "extra"}} {
		if _, err := arguments(a); err == nil {
			t.Fatal("accepted", a)
		}
	}
	a, err := arguments(nil)
	if err != nil || a.Write || a.UpdateMemory != 2048 {
		t.Fatal(a, err)
	}
}

func TestProcessTimeout(t *testing.T) {
	dir := t.TempDir()
	r := runProcess(context.Background(), []string{"bash", "-c", "printf partial; sleep 10"}, dir, "timeout", 0.03, nil, "")
	if r["status"] != "FAIL" || r["error"] == nil {
		t.Fatal(r)
	}
	b, err := os.ReadFile(filepath.Join(dir, "timeout.stdout.txt"))
	if err != nil || string(b) != "partial" {
		t.Fatal(string(b), err)
	}
}

func TestVirtualBusyErrorFallback(t *testing.T) {
	h := fakeVerifier(t, "")
	for _, layer := range []string{"c", "go"} {
		r := h.v.record(layer, "vbusy", M{"status": "FAIL", "error": "query failed", "probe": M{"ok": false, "error": "query failed"}}, 1)
		if r["status"] != "PASS" || field(r["data"], "busy") != 0 || r["fallback_error"] != "query failed" || data(r, "busy") != nil {
			t.Fatalf("%s fallback: %#v", layer, r)
		}
		if !strings.Contains(tableSuccess(r), "默认") {
			t.Fatalf("missing fallback explanation: %s", tableSuccess(r))
		}
	}
	good := h.v.record("go", "vbusy", M{"status": "PASS", "data": M{"busy": 42}}, 1)
	if !equal(data(good, "busy"), 42) {
		t.Fatalf("measured value changed: %#v", good)
	}
	timeout := h.v.record("go", "vbusy", M{"status": "FAIL", "error": "timeout"}, 1)
	if timeout["status"] != "FAIL" {
		t.Fatalf("timeout hidden: %#v", timeout)
	}
	other := h.v.record("c", "pbusy", M{"status": "FAIL", "error": "query failed", "probe": M{"ok": false}}, 1)
	if other["status"] != "FAIL" {
		t.Fatalf("other error hidden: %#v", other)
	}
}
