// Copyright (c) 2026 Hygon Information Technology Co., Ltd.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

func (v *Verifier) configIDs() (map[int]bool, error) {
	ids := map[int]bool{}
	entries, err := os.ReadDir(v.configDir)
	if err != nil {
		if !os.IsNotExist(err) {
			v.note("config enumeration", "WARN", err.Error())
		}
		if os.IsNotExist(err) {
			return ids, nil
		}
		return ids, err
	}
	pattern := regexp.MustCompile(`^vdev(\d+)\.conf$`)
	for _, entry := range entries {
		if m := pattern.FindStringSubmatch(entry.Name()); m != nil {
			if id, err := strconv.ParseInt(m[1], 10, 32); err == nil {
				ids[int(id)] = true
			}
		}
	}
	return ids, nil
}
func (v *Verifier) busyEvidence(id int, result M) {
	name := fmt.Sprintf("vbusy[%d] Go semantics", id)
	if result["fallback_error"] != nil {
		v.note(name, "SKIP", "query failed; default 0 is not a sample")
		return
	}
	if !ok(result) {
		v.note(name, "SKIP", "Go utilisation query failed or was not executed; sampling cannot be confirmed")
		return
	}
	bytes, err := os.ReadFile(filepath.Join(v.configDir, fmt.Sprintf("vdev%d.conf", id)))
	if err == nil {
		cu := regexp.MustCompile(`(?m)^\s*cu_count:\s*(\d+)\s*$`).FindStringSubmatch(string(bytes))
		physical := regexp.MustCompile(`(?m)^\s*device_id:\s*(\d+)\s*$`).FindStringSubmatch(string(bytes))
		if cu != nil && physical != nil {
			if cu[1] == "0" {
				v.note(name, "WARN", "physical fallback")
			} else {
				v.note(name, "PASS", "vHCU sample")
			}
			return
		}
		v.note(name, "WARN", "configuration missing valid cu_count/device_id; Go may return synthetic 0,nil")
		return
	}
	v.note(name, "WARN", "Go may return synthetic 0,nil without sampling: "+err.Error())
}

// writeSnapshot requires independent HY and Go views to agree before mutation.
func (v *Verifier) writeSnapshot(tag string) (map[int]M, bool) {
	hy := v.call("hy", "vlist", 0, 0, 0)
	count := v.call("go", "vcount", 0, 0, 0)
	goList := v.call("go", "vlist", 0, 0, 0)
	config, configErr := v.configIDs()
	if configErr == nil && equal(hy["returncode"], 0) && strings.TrimSpace(clean(text(hy["stdout"]))) == "" && !cliError.MatchString(clean(text(hy["stderr"]))) && ok(count) && equal(data(count, "count"), 0) && ok(goList) && goList["data"] != nil && len(records(goList["data"])) == 0 && len(config) == 0 {
		hy["status"], hy["data"] = "PASS", []M{}
		delete(hy, "error")
	}
	complete := configErr == nil && ok(hy) && ok(count) && ok(goList) && hy["data"] != nil && goList["data"] != nil
	hl, hyValid := readList(hy["data"])
	gl, goValid := readList(goList["data"])
	complete = complete && hyValid && goValid
	hids, gids := listIDs(hl), listIDs(gl)
	for _, list := range [][]M{hl, gl} {
		seen := map[int]bool{}
		for _, item := range list {
			id, valid := readID(item["id"])
			if !valid || seen[id] {
				complete = false
			}
			seen[id] = true
		}
	}
	if !reflect.DeepEqual(hids, gids) || !equal(data(count, "count"), len(hids)) {
		complete = false
	}
	for id := range config {
		if !containsID(hids, id) {
			complete = false
		}
	}
	v.compareRead(tag+".vcount", M{"hy": len(hl), "go": data(count, "count")}, false)
	byHY, byGo := map[int]M{}, map[int]M{}
	for _, item := range hl {
		byHY[integer(item["id"])] = item
	}
	for _, item := range gl {
		byGo[integer(item["id"])] = item
	}
	state := map[int]M{}
	for _, id := range hids {
		h := v.call("hy", "vinfo", id, 0, 0)
		g := v.call("go", "vinfo", id, 0, 0)
		hm, gm := object(h["data"]), object(g["data"])
		if !ok(h) || !ok(g) || !equal(hm["id"], id) || !equal(gm["id"], id) || !sameIdentity(hm, gm) || !sameIdentity(hm, byHY[id]) || !sameIdentity(hm, byGo[id]) {
			complete = false
		}
		for _, field := range []string{"physical_id", "cus", "memory_total"} {
			if hm[field] == nil || gm[field] == nil || byHY[id][field] == nil || byGo[id][field] == nil {
				complete = false
			}
			v.compareRead(fmt.Sprintf("%s[%d].%s", tag, id, field), M{"hy": hm[field], "go": gm[field]}, false)
		}
		state[id] = gm
	}
	status := "WARN"
	if complete {
		status = "PASS"
	}
	v.note(tag+".snapshot", status, "HY and Go IDs, count and static resources must agree")
	return state, complete
}

func containsID(ids []int, wanted int) bool {
	for _, id := range ids {
		if id == wanted {
			return true
		}
	}
	return false
}

func (v *Verifier) snapshot(tag string) (map[int]M, bool) {
	v.sources = map[int]map[string]M{}
	hy := v.call("hy", "vlist", 0, 0, 0)
	counts := map[string]M{"c": v.call("c", "vcount", 0, 0, 0), "go": v.call("go", "vcount", 0, 0, 0)}
	goListCall := v.call("go", "vlist", 0, 0, 0)
	configIDs, configErr := v.configIDs()
	// Blank CLI output only becomes an empty list with independent corroboration.
	if configErr == nil && equal(hy["returncode"], 0) && strings.TrimSpace(clean(text(hy["stdout"]))) == "" && !cliError.MatchString(clean(text(hy["stderr"]))) &&
		ok(counts["c"]) && ok(counts["go"]) && equal(data(counts["c"], "count"), 0) && equal(data(counts["go"], "count"), 0) &&
		ok(goListCall) && goListCall["data"] != nil && len(records(goListCall["data"])) == 0 && len(configIDs) == 0 {
		hy["status"], hy["data"], hy["empty_output_corroborated"] = "PASS", []M{}, true
		delete(hy, "error")
		v.note(tag+".empty-cli-list", "WARN", "blank CLI output corroborated by C/Go zero counts and Go/config enumeration")
	}
	hyList, goList := []M{}, []M{}
	if ok(hy) {
		hyList = records(hy["data"])
	}
	if ok(goListCall) {
		goList = records(goListCall["data"])
	}
	v.lastGoList = goList
	ids := configIDs
	byID := map[string]map[int]M{"hy": {}, "go": {}}
	complete := configErr == nil && ok(hy) && ok(goListCall) && ok(counts["c"]) && ok(counts["go"])
	for layer, list := range map[string][]M{"hy": hyList, "go": goList} {
		for _, item := range list {
			if item["id"] == nil {
				complete = false
				continue
			}
			id := integer(item["id"])
			ids[id] = true
			byID[layer][id] = item
		}
		if len(byID[layer]) != len(list) {
			v.note(tag+"."+layer+".ids", "FAIL", "missing or duplicate virtual IDs")
			complete = false
		}
	}
	var hyCount any
	if ok(hy) {
		hyCount = len(hyList)
	}
	v.compare(tag+".vcount", M{"hy": hyCount, "c": data(counts["c"], "count"), "go": data(counts["go"], "count")}, false)
	if complete && (!reflect.DeepEqual(listIDs(hyList), listIDs(goList)) || !equal(data(counts["c"], "count"), len(ids)) || !equal(data(counts["go"], "count"), len(ids))) {
		v.note(tag+".enumeration", "FAIL", "ID sets/counts differ, or enumeration incomplete")
		complete = false
	}
	ordered := []int{}
	for id := range ids {
		ordered = append(ordered, id)
	}
	sort.Ints(ordered)
	canonical := map[int]M{}
	for _, id := range ordered {
		if v.ctx.Err() != nil {
			complete = false
			break
		}
		values := v.triplet("vinfo", id, []string{"id", "physical_id", "cus", "memory_total", "memory_used", "container_id"}, []string{"memory_used"})
		if allOK(values) {
			canonical[id] = object(values["c"]["data"])
			v.sources[id] = map[string]M{}
			for _, layer := range layers {
				m := object(values[layer]["data"])
				v.sources[id][layer] = m
				if !sameIdentity(canonical[id], m) || !equal(m["id"], id) {
					complete = false
				}
			}
			for _, k := range []string{"physical_id", "cus", "memory_total"} {
				compared := v.compare(fmt.Sprintf("%s[%d].list.%s", tag, id, k), M{"hy": byID["hy"][id][k], "go": byID["go"][id][k], "c": canonical[id][k]}, false)
				if !ok(compared) {
					complete = false
				}
			}
		} else {
			complete = false
		}
		busy := v.triplet("vbusy", id, []string{"busy"}, []string{"busy"})
		v.busyEvidence(id, busy["go"])
	}
	if len(ids) == 0 {
		v.note(tag+".single-vHCU APIs", "SKIP", "no discovered vHCU; per-vHCU APIs were not exercised")
	}
	status, reason := "WARN", "incomplete snapshot; forbidden as write baseline"
	if complete {
		status, reason = "PASS", "complete tri-layer snapshot"
	}
	v.note(tag+".snapshot", status, reason)
	return canonical, complete
}

func (v *Verifier) readonly() error {
	if !v.args.Write {
		return v.readSelected()
	}
	v.call("hy", "help", 0, 0, 0)
	v.call("hy", "version", 0, 0, 0)
	counts := v.triplet("count", 0, []string{"count"}, nil)
	v.triplet("rsmi_count", 0, []string{"count"}, nil)
	v.maximum = v.call("c", "max", 0, 0, 0)
	v.triplet("encryption", 0, []string{"enabled"}, nil)
	snapshot, complete := v.snapshot("read")
	count := 0
	for _, r := range counts {
		if ok(r) && integer(data(r, "count")) > count {
			count = integer(data(r, "count"))
		}
	}
	for id := 0; id < count; id++ {
		v.physicalIDs = append(v.physicalIDs, id)
	}
	selected := v.physicalIDs
	if v.args.HasDevice {
		selected = []int{v.args.Device}
	}
	if len(selected) == 0 {
		v.note("physical device checks", "SKIP", "enumeration failed or found no physical devices")
	}
	for _, id := range selected {
		if err := v.ctx.Err(); err != nil {
			return err
		}
		v.triplet("pinfo", id, []string{"id", "physical_id", "cus", "memory_total", "memory_used"}, []string{"memory_used"})
		v.triplet("remaining", id, []string{"remaining_cus", "remaining_memory"}, nil)
		v.triplet("pbusy", id, []string{"busy"}, []string{"busy"})
		refs := v.triplet("bdf", id, []string{"bdf"}, nil)
		v.physicalRefs[id] = refs
		for _, virtual := range v.lastGoList {
			if equal(virtual["physical_id"], id) {
				v.compare(fmt.Sprintf("VDeviceInfos[%v].bdf", virtual["id"]), M{"hy": data(refs["hy"], "bdf"), "c": data(refs["c"], "bdf"), "go": virtual["bdf"]}, false)
			}
		}
		result := v.call("go", "vbyphysical", id, 0, 0)
		if complete && ok(result) {
			expected := onPhysical(snapshot, id)
			good := reflect.DeepEqual(ints(data(result, "ids")), expected) && equal(data(result, "count"), len(expected))
			v.note(fmt.Sprintf("VDeviceByDvInd[%d]", id), verdict(good), fmt.Sprintf("expected IDs %v", expected))
		}
		v.composite("physical", snapshot, complete, id)
	}
	v.composite("all", snapshot, complete, 0)
	v.composite("deviceinfos", snapshot, complete, 0)
	return v.ctx.Err()
}
func verdict(good bool) string {
	if good {
		return "PASS"
	}
	return "FAIL"
}
func onPhysical(snapshot map[int]M, physical int) []int {
	ids := []int{}
	for id, item := range snapshot {
		if equal(item["physical_id"], physical) {
			ids = append(ids, id)
		}
	}
	sort.Ints(ids)
	return ids
}
func (v *Verifier) composite(op string, snapshot map[int]M, complete bool, id int) {
	r := v.call("go", op, id, 0, 0)
	if !ok(r) || !complete {
		v.note(op+".comparison", "SKIP", "requires complete vHCU snapshot and successful Go call")
		return
	}
	required := v.physicalIDs
	if op == "physical" {
		required = []int{id}
	}
	list := records(r["data"])
	actual := listIDs(list)
	if len(required) > 0 && !reflect.DeepEqual(actual, required) {
		v.note(op+".physical-records", "FAIL", fmt.Sprintf("expected physical IDs %v, got %v", required, actual))
	}
	for _, item := range list {
		physical := integer(item["id"])
		expected := onPhysical(snapshot, physical)
		good := equal(item["count"], len(expected))
		if item["ids"] != nil {
			good = good && reflect.DeepEqual(ints(item["ids"]), expected)
		}
		v.note(fmt.Sprintf("%s[%d]", op, physical), verdict(good), fmt.Sprintf("expected IDs %v", expected))
		if op == "deviceinfos" {
			continue
		}
		v.compare(fmt.Sprintf("%s[%d].max", op, physical), M{"hy": nil, "c": data(v.maximum, "count"), "go": item["max"]}, false)
		refs := v.physicalRefs[physical]
		if refs == nil {
			refs = map[string]M{"c": v.call("c", "bdf", physical, 0, 0)}
			v.physicalRefs[physical] = refs
		}
		bdfs := M{"hy": data(refs["hy"], "bdf"), "c": data(refs["c"], "bdf"), "go": item["bdf"]}
		v.compare(fmt.Sprintf("%s[%d].bdf", op, physical), bdfs, false)
		virtuals := records(item["vdevices"])
		if item["vdevices"] == nil || !reflect.DeepEqual(listIDs(virtuals), expected) {
			v.note(op+".virtual-records", "FAIL", "composite virtual records absent, duplicated or incomplete")
			continue
		}
		for _, virtual := range virtuals {
			vid := integer(virtual["id"])
			for _, k := range []string{"physical_id", "cus", "memory_total"} {
				v.compare(fmt.Sprintf("%s[%d].%s", op, vid, k), M{"hy": v.sources[vid]["hy"][k], "c": snapshot[vid][k], "go": virtual[k]}, false)
			}
			v.compare(fmt.Sprintf("%s[%d].virtual_bdf", op, vid), M{"hy": bdfs["hy"], "c": bdfs["c"], "go": virtual["bdf"]}, false)
		}
	}
}
