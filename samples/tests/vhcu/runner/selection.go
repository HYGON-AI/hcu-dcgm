// Copyright (c) 2026 Hygon Information Technology Co., Ltd.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"math"
	"reflect"
	"strconv"
	"strings"
)

func (a Args) selectedLayers() []string {
	if a.Write && !a.All {
		return []string{"hy", "go"}
	}
	selected := []string{}
	if a.SelectHY {
		selected = append(selected, "hy")
	}
	if a.SelectC {
		selected = append(selected, "c")
	}
	if a.SelectGo {
		selected = append(selected, "go")
	}
	if len(selected) == 0 {
		return []string{"hy", "c", "go"}
	}
	return selected
}

func (v *Verifier) layerEnabled(layer string) bool {
	for _, selected := range v.args.selectedLayers() {
		if selected == layer {
			return true
		}
	}
	return false
}

func withinTolerance(values []any, tolerance float64) bool {
	if len(values) == 0 {
		return false
	}
	low, high := math.Inf(1), math.Inf(-1)
	for _, value := range values {
		n, err := strconv.ParseFloat(text(value), 64)
		if err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
			return false
		}
		low, high = math.Min(low, n), math.Max(high, n)
	}
	return high-low <= tolerance
}

// Capability comes from the corresponding API, never from whether a value happened
// to be returned. A failed required participant therefore cannot disappear.
func readFieldSupported(name, layer string) bool {
	operation := strings.SplitN(strings.SplitN(name, "[", 2)[0], ".", 2)[0]
	field := name[strings.LastIndex(name, ".")+1:]
	if operation == "rsmi_count" {
		return layer != "hy"
	}
	if operation == "max" {
		return layer == "c"
	}
	if field == "max" {
		return layer == "c" || layer == "go"
	}
	if field == "busy" || field == "memory_used" || field == "container_id" {
		return layer != "hy"
	}
	return true
}

func (v *Verifier) compareRead(name string, values M, dynamic bool) M {
	participants := []string{}
	selected := v.args.selectedLayers()
	filtered := M{}
	missing := []string{}
	present := []any{}
	for _, layer := range selected {
		if !readFieldSupported(name, layer) {
			continue
		}
		participants = append(participants, layer)
		filtered[layer] = values[layer]
		if values[layer] == nil {
			missing = append(missing, layer)
		} else {
			present = append(present, values[layer])
		}
	}
	scope := "single"
	if len(participants) == 2 {
		scope = "two-way"
	} else if len(participants) == 3 {
		scope = "three-way"
	}
	r := M{"name": name, "status": "PASS", "values": filtered, "missing": missing, "dynamic": dynamic, "participants": participants, "scope": scope, "call_count": len(v.calls)}
	switch {
	case len(missing) > 0:
		r["status"], r["reason"] = "N/A", "required field absent or corresponding call failed: "+strings.Join(missing, ", ")
	case len(selected) == 1 && len(participants) == 1:
		r["status"], r["reason"] = "SKIP", "未启用跨层比较：本轮为单层测试"
	case len(participants) < 2:
		r["status"], r["reason"] = "N/A", "no corresponding field in at least two selected layers"
	default:
		same := true
		for _, value := range present[1:] {
			if strings.HasSuffix(name, ".ids") || strings.HasSuffix(name, ".virtual_ids") {
				left, leftOK := readIDs(present[0])
				right, rightOK := readIDs(value)
				same = same && leftOK && rightOK && reflect.DeepEqual(left, right)
			} else {
				same = same && equal(present[0], value)
			}
		}
		if dynamic && v.args.Tolerance != nil {
			same = withinTolerance(present, *v.args.Tolerance)
		}
		if !same {
			r["status"] = "FAIL"
			if dynamic && v.args.Tolerance == nil {
				r["status"] = "WARN"
				r["reason"] = "dynamic values were sampled separately; no strict tolerance configured"
			}
		}
	}
	v.checks = append(v.checks, r)
	return r
}
