// Copyright (c) 2026 Hygon Information Technology Co., Ltd.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// All hardware effects stop at Verifier.external; scheduling, validation and checks are real.
func selectedFixture(t *testing.T, selected ...string) *fakeDevice {
	t.Helper()
	h := fakeVerifier(t, "")
	h.v.args.Write, h.v.args.HasDevice = false, false
	for _, layer := range selected {
		switch layer {
		case "hy":
			h.v.args.SelectHY = true
		case "c":
			h.v.args.SelectC = true
		case "go":
			h.v.args.SelectGo = true
		}
	}
	h.world = map[int]M{7: {"id": 7, "reported_id": 7, "physical_id": 0, "cus": 8, "memory_total": int64(1073741824), "memory_used": 0, "container_id": 0, "bdf": "0000:00:07.0"}}
	h.v.external = func(layer, op string, id, cus, mem int) M {
		r := h.call(layer, op, id, cus, mem)
		switch op {
		case "help", "version":
			r["data"] = M{"text": "supported"}
		case "count":
			r["data"] = M{"count": 1, "devices": []M{{"id": 0, "physical_id": 0, "cus": 120, "memory_total": int64(68702699520)}}}
		case "rsmi_count":
			r["data"] = M{"count": 1}
		case "pinfo":
			r["data"] = M{"id": id, "physical_id": id, "cus": 120, "memory_total": int64(68702699520), "memory_used": 0}
		case "vbyphysical":
			ids := []int{}
			for _, vid := range sortedIDs(h.world) {
				if equal(h.world[vid]["physical_id"], id) {
					ids = append(ids, vid)
				}
			}
			r["data"] = M{"count": len(ids), "ids": ids}
		case "all", "physical", "deviceinfos":
			ids := []int{}
			virtuals := []M{}
			for _, vid := range sortedIDs(h.world) {
				ids = append(ids, vid)
				virtuals = append(virtuals, clone(h.world[vid]))
			}
			r["data"] = []M{{"id": 0, "count": len(ids), "ids": ids, "max": 4, "bdf": "0000:00:07.0", "vdevices": virtuals}}
		}
		return r
	}
	for id := range h.world {
		if err := os.WriteFile(filepath.Join(h.v.configDir, fmt.Sprintf("vdev%d.conf", id)), []byte("cu_count: 8\ndevice_id: 0\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return h
}

func TestSelectedReadSevenCombinations(t *testing.T) {
	for _, selected := range [][]string{{"hy"}, {"c"}, {"go"}, {"hy", "c"}, {"hy", "go"}, {"c", "go"}, {"hy", "c", "go"}} {
		t.Run(strings.Join(selected, "+"), func(t *testing.T) {
			h := selectedFixture(t, selected...)
			if err := h.v.readSelected(); err != nil {
				t.Fatal(err)
			}
			if h.v.incomplete {
				t.Fatal("complete fixture reported incomplete")
			}
			seen := map[string]bool{}
			for _, r := range h.v.calls {
				if !containsLayer(selected, text(r["layer"])) {
					t.Fatal("unselected layer executed", r)
				}
				if r["status"] == "FAIL" {
					t.Fatal("valid call rejected", r)
				}
				seen[text(r["layer"])+"/"+text(r["operation"])] = true
				switch r["operation"] {
				case "create", "update", "cycle", "destroy", "destroy_all", "encrypt":
					t.Fatal("read mode mutated", r)
				}
			}
			for _, layer := range selected {
				if !seen[layer+"/count"] || !seen[layer+"/encryption"] || !seen[layer+"/vinfo"] {
					t.Fatal("selected layer was not exercised", layer, seen)
				}
			}
			if containsLayer(selected, "go") {
				for _, op := range []string{"count", "rsmi_count", "pinfo", "remaining", "vcount", "vlist", "vinfo", "vbusy", "pbusy", "encryption", "bdf", "vbyphysical", "physical", "all", "deviceinfos"} {
					if !seen["go/"+op] {
						t.Fatal("missing Go read API", op)
					}
				}
			}
			for _, c := range h.v.checks {
				if c["status"] == "FAIL" {
					t.Fatal("valid fixture failed", c)
				}
				if len(selected) == 1 && c["values"] != nil && c["scope"] != "single" {
					t.Fatal("single layer counted as cross-layer", c)
				}
			}
		})
	}
}

func containsLayer(layers []string, wanted string) bool {
	for _, layer := range layers {
		if layer == wanted {
			return true
		}
	}
	return false
}

func TestSelectedComparisonParticipantsAndMissingFields(t *testing.T) {
	cases := []struct {
		name         string
		selected     []string
		values       M
		want         string
		participants []string
		scope        string
	}{
		{"pinfo[0].cus", []string{"hy", "c"}, M{"hy": 8, "c": 8, "go": 99}, "PASS", []string{"hy", "c"}, "two-way"},
		{"pinfo[0].cus", []string{"hy", "c", "go"}, M{"hy": 8, "c": 8}, "N/A", []string{"hy", "c", "go"}, "three-way"},
		{"vbusy[7].busy", []string{"hy", "c", "go"}, M{"c": 0, "go": 0}, "PASS", []string{"c", "go"}, "two-way"},
		{"vinfo[7].memory_used", []string{"hy", "c", "go"}, M{"c": 0, "go": 0}, "PASS", []string{"c", "go"}, "two-way"},
		{"vinfo[7].container_id", []string{"hy", "c", "go"}, M{"c": 0, "go": 0}, "PASS", []string{"c", "go"}, "two-way"},
		{"pinfo[0].cus", []string{"go"}, M{"go": 8}, "SKIP", []string{"go"}, "single"},
		{"vbusy[7].busy", []string{"hy", "go"}, M{"go": 0}, "N/A", []string{"go"}, "single"},
	}
	for _, tt := range cases {
		t.Run(tt.name+strings.Join(tt.selected, ""), func(t *testing.T) {
			h := selectedFixture(t, tt.selected...)
			got := h.v.compareRead(tt.name, tt.values, false)
			if got["status"] != tt.want || got["scope"] != tt.scope || !reflect.DeepEqual(got["participants"], tt.participants) {
				t.Fatal(got)
			}
			if len(h.v.checks) != 1 {
				t.Fatal("comparison was not recorded")
			}
		})
	}
}

func TestSelectedDynamicToleranceAndMissingDoesNotPass(t *testing.T) {
	h := selectedFixture(t, "c", "go")
	if got := h.v.compareRead("vbusy[7].busy", M{"c": 0, "go": 10}, true); got["status"] != "WARN" {
		t.Fatal(got)
	}
	tolerance := 2.0
	h.v.args.Tolerance = &tolerance
	if got := h.v.compareRead("vbusy[7].busy", M{"c": 0, "go": 10}, true); got["status"] != "FAIL" {
		t.Fatal(got)
	}
	if got := h.v.compareRead("vbusy[7].busy", M{"c": "unknown", "go": "n/a"}, true); got["status"] != "FAIL" {
		t.Fatal(got)
	}
	if got := h.v.compareRead("vbusy[7].busy", M{"c": 0}, true); got["status"] != "N/A" {
		t.Fatal(got)
	}
}

func TestSelectedCEnumerationUsesOnlySuccessfulUniqueSparseIDs(t *testing.T) {
	for _, fault := range []string{"", "missing-candidate", "wrong-id", "failed-candidate"} {
		t.Run(fault, func(t *testing.T) {
			h := selectedFixture(t, "c")
			h.world[1007] = clone(h.world[7])
			h.world[1007]["id"], h.world[1007]["reported_id"] = 1007, 1007
			if fault != "missing-candidate" {
				if err := os.WriteFile(filepath.Join(h.v.configDir, "vdev1007.conf"), nil, 0600); err != nil {
					t.Fatal(err)
				}
			}
			real := h.v.external
			h.v.external = func(layer, op string, id, cus, mem int) M {
				r := real(layer, op, id, cus, mem)
				if op == "vinfo" && id == 1007 {
					if fault == "wrong-id" {
						object(r["data"])["id"] = 7
					}
					if fault == "failed-candidate" {
						r["status"], r["error"] = "FAIL", "stale candidate"
					}
				}
				return r
			}
			if err := h.v.readSelected(); err != nil {
				t.Fatal(err)
			}
			if h.v.incomplete != (fault != "") {
				t.Fatal("wrong enumeration result", h.v.incomplete, fault)
			}
			if fault == "" && h.v.sources[1007]["c"] == nil {
				t.Fatal("sparse ID not read")
			}
			for _, r := range h.v.calls {
				if r["operation"] == "vinfo" && !equal(r["id"], 7) && !equal(r["id"], 1007) {
					t.Fatal("assumed contiguous IDs", r)
				}
			}
		})
	}
}

func TestSelectedBlankHYListIsIncompleteUnlessSelectedLayerProvesZero(t *testing.T) {
	for _, selection := range [][]string{{"hy"}, {"hy", "c"}, {"hy", "go"}} {
		t.Run(strings.Join(selection, "+"), func(t *testing.T) {
			h := selectedFixture(t, selection...)
			h.world = map[int]M{}
			if err := os.Remove(filepath.Join(h.v.configDir, "vdev7.conf")); err != nil {
				t.Fatal(err)
			}
			real := h.v.external
			h.v.external = func(layer, op string, id, cus, mem int) M {
				if layer == "hy" && op == "vlist" {
					return M{"status": "FAIL", "returncode": 0, "stdout": "", "stderr": "", "error": "no recognizable records or explicit empty-list message"}
				}
				return real(layer, op, id, cus, mem)
			}
			if err := h.v.readSelected(); err != nil {
				t.Fatal(err)
			}
			if h.v.incomplete != (len(selection) == 1) {
				t.Fatal("blank list incorrectly interpreted", h.v.incomplete)
			}
			for _, r := range h.v.calls {
				if !containsLayer(selection, text(r["layer"])) {
					t.Fatal("corroboration invoked unselected layer", r)
				}
			}
		})
	}
}

func TestSelectedMissingFieldIsARealCallFailure(t *testing.T) {
	h := selectedFixture(t, "hy", "c", "go")
	real := h.v.external
	h.v.external = func(layer, op string, id, cus, mem int) M {
		r := real(layer, op, id, cus, mem)
		if layer == "go" && op == "pinfo" {
			delete(object(r["data"]), "cus")
		}
		return r
	}
	if err := h.v.readSelected(); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, r := range h.v.calls {
		if r["layer"] == "go" && r["operation"] == "pinfo" {
			found = true
			if r["status"] != "FAIL" {
				t.Fatal("missing field passed", r)
			}
		}
	}
	if !found {
		t.Fatal("pinfo never tested")
	}
	for _, c := range h.v.checks {
		if c["name"] == "pinfo[0].cus" && c["status"] == "PASS" {
			t.Fatal("missing value silently compared as zero", c)
		}
	}
}

func TestSelectedGoAggregateValidationDoesNotInventCrossLayerPasses(t *testing.T) {
	for _, fault := range []string{"", "swallowed-record", "wrong-reported-id", "wrong-count", "call-error"} {
		t.Run(fault, func(t *testing.T) {
			h := selectedFixture(t, "go")
			real := h.v.external
			h.v.external = func(layer, op string, id, cus, mem int) M {
				r := real(layer, op, id, cus, mem)
				if op == "all" {
					switch fault {
					case "swallowed-record":
						records(r["data"])[0]["vdevices"] = []M{}
					case "wrong-reported-id":
						records(records(r["data"])[0]["vdevices"])[0]["reported_id"] = 999
					case "wrong-count":
						records(r["data"])[0]["count"] = 2
					case "call-error":
						r["status"], r["error"] = "FAIL", "aggregate failed"
					}
				}
				return r
			}
			if err := h.v.readSelected(); err != nil {
				t.Fatal(err)
			}
			failed := false
			for _, r := range h.v.calls {
				failed = failed || r["status"] == "FAIL"
			}
			for _, r := range h.v.checks {
				failed = failed || r["status"] == "FAIL"
				if r["values"] != nil && r["scope"] != "single" {
					t.Fatal("Go internal check claimed cross-layer", r)
				}
			}
			if failed != (fault != "") {
				t.Fatal("wrong Go aggregate validation", failed, fault)
			}
		})
	}
}

func TestSelectedDefaultRetainsThreeLayerRead(t *testing.T) {
	h := selectedFixture(t)
	if !reflect.DeepEqual(h.v.args.selectedLayers(), []string{"hy", "c", "go"}) {
		t.Fatal(h.v.args.selectedLayers())
	}
	if err := h.v.readSelected(); err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, r := range h.v.calls {
		seen[text(r["layer"])] = true
	}
	for _, layer := range []string{"hy", "c", "go"} {
		if !seen[layer] {
			t.Fatal("default dropped layer", layer)
		}
	}
}

func TestSelectedUint64ContainerSentinelRemainsAValidValue(t *testing.T) {
	h := selectedFixture(t, "c", "go")
	h.world[7]["container_id"] = uint64(18446744073709551615)
	if err := h.v.readSelected(); err != nil {
		t.Fatal(err)
	}
	for _, r := range h.v.calls {
		if r["status"] == "FAIL" {
			t.Fatal("unsigned ABI field was truncated or rejected", r)
		}
	}
}

func TestSelectedReportsSingleSuccessAndEnumerationExitCodes(t *testing.T) {
	for _, layer := range []string{"hy", "c", "go"} {
		t.Run(layer, func(t *testing.T) {
			h := selectedFixture(t, layer)
			if err := h.v.readSelected(); err != nil {
				t.Fatal(err)
			}
			if code, err := h.v.saveReports(); err != nil || code != 0 {
				t.Fatal(code, err)
			}
			var report M
			b, err := os.ReadFile(filepath.Join(h.v.output, "report.json"))
			if err != nil {
				t.Fatal(err)
			}
			if err = decode(string(b), &report); err != nil {
				t.Fatal(err)
			}
			if !equal(report["verified_three_way_fields"], 0) || !equal(report["verified_two_way_fields"], 0) || report["overall"] != "PASS" {
				t.Fatal(report["overall"], report["verified_three_way_fields"], report["verified_two_way_fields"])
			}
		})
	}
	h := selectedFixture(t, "c")
	if err := os.Remove(filepath.Join(h.v.configDir, "vdev7.conf")); err != nil {
		t.Fatal(err)
	}
	if err := h.v.readSelected(); err != nil {
		t.Fatal(err)
	}
	if code, err := h.v.saveReports(); err != nil || code != 2 {
		t.Fatal("insufficient C enumeration must exit 2", code, err)
	}
}

func TestSelectedGoSingleInfoUsesItsActualResourceOnlyProtocol(t *testing.T) {
	h := selectedFixture(t, "c", "go")
	real := h.v.external
	h.v.external = func(layer, op string, id, cus, mem int) M {
		r := real(layer, op, id, cus, mem)
		if layer == "go" && op == "vinfo" {
			object(r["data"])["reported_id"] = 0
			object(r["data"])["bdf"] = ""
		}
		return r
	}
	if err := h.v.readSelected(); err != nil {
		t.Fatal(err)
	}
	for _, r := range h.v.calls {
		if r["status"] == "FAIL" {
			t.Fatal("valid direct resource return rejected", r)
		}
	}
}

func TestSelectedIDComparisonNormalizesProbeJSONAndCapturesCallBoundary(t *testing.T) {
	for _, values := range []M{
		{"hy": []int{0, 1}, "c": []int{0, 1}, "go": []any{json.Number("0"), json.Number("1")}},
		{"hy": []int{}, "c": []int{}, "go": []any{}},
	} {
		h := selectedFixture(t, "hy", "c", "go")
		h.v.readCall("go", "count", 0)
		r := h.v.compareRead("all[0].ids", values, false)
		if r["status"] != "PASS" {
			t.Fatal("same IDs with different JSON slice types must agree", r)
		}
		if !equal(r["call_count"], 1) {
			t.Fatal("comparison lost the boundary of its source calls", r)
		}
	}
}
