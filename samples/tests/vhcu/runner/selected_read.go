// Copyright (c) 2026 Hygon Information Technology Co., Ltd.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// This read-only snapshot is independent of snapshot(), which remains the
// complete three-layer ownership baseline for every write and recovery path.
var readBDF = regexp.MustCompile(`^[0-9a-fA-F]{4}:[0-9a-fA-F]{2}:[0-9a-fA-F]{2}\.[0-7]$`)

type selectedSnapshot struct {
	listed   map[string]map[int]M
	details  map[string]map[int]M
	complete map[string]bool
	counts   map[string]M
}

func readID(value any) (int, bool) {
	n, valid := number(value)
	if !valid || !n.IsInt() || n.Sign() < 0 {
		return 0, false
	}
	parsed, err := strconv.ParseInt(n.Num().String(), 10, strconv.IntSize)
	return int(parsed), err == nil
}
func readList(value any) ([]M, bool) {
	switch list := value.(type) {
	case []M:
		return list, true
	case []any:
		out := []M{}
		for _, item := range list {
			m, valid := item.(map[string]any)
			if !valid || m == nil {
				return nil, false
			}
			out = append(out, m)
		}
		return out, true
	}
	return nil, false
}
func readIDs(value any) ([]int, bool) {
	out := []int{}
	seen := map[int]bool{}
	add := func(value any) bool {
		id, valid := readID(value)
		if !valid || seen[id] {
			return false
		}
		seen[id] = true
		out = append(out, id)
		return true
	}
	switch list := value.(type) {
	case []int:
		for _, value := range list {
			if !add(value) {
				return nil, false
			}
		}
	case []any:
		for _, value := range list {
			if !add(value) {
				return nil, false
			}
		}
	default:
		return nil, false
	}
	sort.Ints(out)
	return out, true
}
func requiredReadFields(item M, fields ...string) error {
	for _, field := range fields {
		value := item[field]
		valid := false
		switch field {
		case "enabled":
			_, valid = value.(bool)
		case "bdf":
			valid = readBDF.MatchString(text(value))
		case "id", "physical_id", "reported_id", "count":
			_, valid = readID(value)
		default:
			n, numeric := number(value)
			valid = numeric && n.IsInt() && n.Sign() >= 0 && n.Num().BitLen() <= 64
		}
		if !valid {
			return fmt.Errorf("required field %s absent or invalid", field)
		}
	}
	return nil
}

func readVirtualShape(item M, layer string, enriched bool) error {
	if err := requiredReadFields(item, "id", "physical_id", "cus", "memory_total"); err != nil {
		return err
	}
	if layer == "go" {
		if err := requiredReadFields(item, "memory_used", "container_id"); err != nil {
			return err
		}
		// VDeviceSingleInfo does not populate VdvInd or PciBusNumber.
		// Only the list and composite APIs provide those enriched fields.
		if !enriched {
			return nil
		}
		if err := requiredReadFields(item, "reported_id", "bdf"); err != nil {
			return err
		}
		if !equal(item["reported_id"], item["id"]) {
			return fmt.Errorf("reported virtual ID %v differs from ID %v", item["reported_id"], item["id"])
		}
	} else if layer == "c" {
		return requiredReadFields(item, "memory_used", "container_id")
	}
	return nil
}

func (v *Verifier) readCall(layer, op string, id int) M {
	r := v.call(layer, op, id, 0, 0)
	if !ok(r) {
		return r
	}
	var err error
	item := object(r["data"])
	switch op {
	case "count", "rsmi_count", "vcount", "max":
		err = requiredReadFields(item, "count")
	case "encryption":
		err = requiredReadFields(item, "enabled")
	case "pbusy", "vbusy":
		err = requiredReadFields(item, "busy")
	case "bdf":
		err = requiredReadFields(item, "bdf")
	case "remaining":
		err = requiredReadFields(item, "remaining_cus", "remaining_memory")
	case "pinfo":
		err = requiredReadFields(item, "id", "physical_id", "cus", "memory_total")
		if err == nil && layer != "hy" {
			err = requiredReadFields(item, "memory_used")
		}
		if err == nil && (!equal(item["id"], id) || !equal(item["physical_id"], id)) {
			err = fmt.Errorf("physical identity differs from requested ID %d", id)
		}
	case "vinfo":
		err = readVirtualShape(item, layer, false)
		if err == nil && !equal(item["id"], id) {
			err = fmt.Errorf("virtual identity differs from requested ID %d", id)
		}
	case "vlist":
		list, valid := readList(r["data"])
		if !valid {
			err = fmt.Errorf("required virtual list absent or invalid")
			break
		}
		seen := map[int]bool{}
		for _, item := range list {
			if err = readVirtualShape(item, layer, true); err != nil {
				break
			}
			id, _ := readID(item["id"])
			if seen[id] {
				err = fmt.Errorf("duplicate virtual ID %d", id)
				break
			}
			seen[id] = true
		}
	case "vbyphysical":
		err = requiredReadFields(item, "count")
		ids, valid := readIDs(item["ids"])
		if err == nil && (!valid || !equal(item["count"], len(ids))) {
			err = fmt.Errorf("virtual ID list missing, duplicated or inconsistent with count")
		}
	case "all", "physical", "deviceinfos":
		err = readCompositeShape(op, r["data"])
	}
	if err != nil {
		r["status"], r["error"] = "FAIL", err.Error()
	}
	return r
}

func readCompositeShape(op string, value any) error {
	list, valid := readList(value)
	if !valid {
		return fmt.Errorf("required physical list absent or invalid")
	}
	seen := map[int]bool{}
	for _, item := range list {
		if err := requiredReadFields(item, "id", "count"); err != nil {
			return err
		}
		id, _ := readID(item["id"])
		if seen[id] {
			return fmt.Errorf("duplicate physical ID %d", id)
		}
		seen[id] = true
		if op == "deviceinfos" {
			continue
		}
		if err := requiredReadFields(item, "max", "bdf"); err != nil {
			return err
		}
		ids, valid := readIDs(item["ids"])
		if !valid || !equal(item["count"], len(ids)) {
			return fmt.Errorf("physical %d virtual IDs absent, duplicated or inconsistent with count", id)
		}
		virtuals, valid := readList(item["vdevices"])
		if !valid || !reflect.DeepEqual(listIDs(virtuals), ids) {
			return fmt.Errorf("physical %d composite virtual records absent, duplicated or incomplete", id)
		}
		for _, virtual := range virtuals {
			if err := readVirtualShape(virtual, "go", true); err != nil {
				return err
			}
			if !equal(virtual["physical_id"], id) {
				return fmt.Errorf("virtual %v belongs to another physical device", virtual["id"])
			}
		}
	}
	return nil
}

func (v *Verifier) readTriplet(op string, id int, fields, dynamic []string) map[string]M {
	results := map[string]M{}
	for _, layer := range v.args.selectedLayers() {
		supported := true
		switch op {
		case "rsmi_count", "pbusy", "vbusy":
			supported = layer != "hy"
		case "max":
			supported = layer == "c"
		}
		if supported {
			results[layer] = v.readCall(layer, op, id)
		}
	}
	for _, field := range fields {
		values := M{}
		for _, layer := range v.args.selectedLayers() {
			values[layer] = data(results[layer], field)
		}
		dyn := false
		for _, candidate := range dynamic {
			dyn = dyn || field == candidate
		}
		v.compareRead(fmt.Sprintf("%s[%d].%s", op, id, field), values, dyn)
	}
	return results
}

func (v *Verifier) readSelected() error {
	if v.layerEnabled("hy") {
		v.readCall("hy", "help", 0)
		v.readCall("hy", "version", 0)
	}
	counts := v.readTriplet("count", 0, []string{"count"}, nil)
	v.readTriplet("rsmi_count", 0, []string{"count"}, nil)
	if v.layerEnabled("c") {
		v.maximum = v.readCall("c", "max", 0)
	}
	v.readTriplet("encryption", 0, []string{"enabled"}, nil)
	state := v.readSelectedSnapshot()
	physical := map[int]bool{}
	validCount := false
	for _, layer := range v.args.selectedLayers() {
		r := counts[layer]
		if !ok(r) {
			continue
		}
		validCount = true
		n, _ := readID(data(r, "count"))
		if layer == "hy" {
			if devices, valid := readList(data(r, "devices")); valid {
				valid = equal(n, len(devices))
				seen := map[int]bool{}
				for _, item := range devices {
					id, good := readID(item["id"])
					if !good || seen[id] {
						valid = false
						break
					}
					seen[id] = true
					physical[id] = true
				}
				if !valid {
					r["status"], r["error"] = "FAIL", "physical list has missing/duplicate IDs or inconsistent count"
					v.incomplete = true
				}
				continue
			}
			r["status"], r["error"] = "FAIL", "physical list absent from HY enumeration"
			v.incomplete = true
			continue
		}
		for id := 0; id < n; id++ {
			physical[id] = true
		}
	}
	if !validCount {
		v.incomplete = true
		v.note("physical enumeration", "WARN", "no selected layer provided a valid physical count")
	}
	v.physicalIDs = []int{}
	for id := range physical {
		v.physicalIDs = append(v.physicalIDs, id)
	}
	sort.Ints(v.physicalIDs)
	selected := v.physicalIDs
	if v.args.HasDevice {
		selected = []int{v.args.Device}
	}
	if len(selected) == 0 {
		v.note("physical device checks", "SKIP", "no discovered physical devices; per-device APIs were not exercised")
	}
	for _, id := range selected {
		if err := v.ctx.Err(); err != nil {
			return err
		}
		v.readTriplet("pinfo", id, []string{"id", "physical_id", "cus", "memory_total", "memory_used"}, []string{"memory_used"})
		v.readTriplet("remaining", id, []string{"remaining_cus", "remaining_memory"}, nil)
		v.readTriplet("pbusy", id, []string{"busy"}, []string{"busy"})
		refs := v.readTriplet("bdf", id, []string{"bdf"}, nil)
		v.physicalRefs[id] = refs
		if v.layerEnabled("go") {
			for vid, virtual := range state.listed["go"] {
				if equal(virtual["physical_id"], id) {
					v.readSelf("VDeviceInfos.bdf", "go", equal(virtual["bdf"], data(refs["go"], "bdf")), fmt.Sprintf("vHCU %d BDF must match its physical device", vid))
					values := M{"go": virtual["bdf"]}
					for _, layer := range []string{"hy", "c"} {
						values[layer] = data(refs[layer], "bdf")
					}
					v.compareRead(fmt.Sprintf("VDeviceInfos[%d].bdf", vid), values, false)
				}
			}
			v.readByPhysical(state, id)
			v.readComposite("physical", state, id)
		}
	}
	if v.layerEnabled("go") {
		v.readComposite("all", state, 0)
		v.readComposite("deviceinfos", state, 0)
	}
	return v.ctx.Err()
}

func (v *Verifier) readSelectedSnapshot() *selectedSnapshot {
	state := &selectedSnapshot{listed: map[string]map[int]M{}, details: map[string]map[int]M{}, complete: map[string]bool{}, counts: map[string]M{}}
	config, configErr := v.configIDs()
	ids := map[int]bool{}
	lists := map[string]M{}
	for _, layer := range v.args.selectedLayers() {
		state.listed[layer], state.details[layer] = map[int]M{}, map[int]M{}
		if layer != "hy" {
			state.counts[layer] = v.readCall(layer, "vcount", 0)
		}
		if layer != "c" {
			lists[layer] = v.readCall(layer, "vlist", 0)
		}
	}
	if hy := lists["hy"]; hy != nil && !ok(hy) && equal(hy["returncode"], 0) && strings.TrimSpace(clean(text(hy["stdout"]))) == "" && strings.TrimSpace(clean(text(hy["stderr"]))) == "" {
		corroborated := false
		for _, layer := range []string{"c", "go"} {
			if !v.layerEnabled(layer) || !ok(state.counts[layer]) || !equal(data(state.counts[layer], "count"), 0) {
				continue
			}
			if layer == "c" || (ok(lists["go"]) && len(records(lists["go"]["data"])) == 0) {
				corroborated = true
			}
		}
		if corroborated && configErr == nil && len(config) == 0 {
			hy["status"], hy["data"], hy["empty_output_corroborated"] = "PASS", []M{}, true
			delete(hy, "error")
		} else {
			hy["status"], hy["error"] = "SKIP", "empty HY output; unable to establish a complete list or confirm zero virtual devices"
			v.incomplete = true
			v.note("read.hy.enumeration", "WARN", text(hy["error"]))
		}
	}
	for _, layer := range v.args.selectedLayers() {
		if layer == "c" {
			for id := range config {
				ids[id] = true
			}
			continue
		}
		r := lists[layer]
		state.complete[layer] = ok(r)
		if !ok(r) {
			v.incomplete = true
			continue
		}
		for _, item := range records(r["data"]) {
			id, _ := readID(item["id"])
			state.listed[layer][id] = item
			ids[id] = true
		}
		if layer == "go" {
			v.lastGoList = records(r["data"])
			if !ok(state.counts[layer]) || !equal(data(state.counts[layer], "count"), len(state.listed[layer])) {
				state.complete[layer] = false
				v.incomplete = true
				if ok(state.counts[layer]) {
					v.readSelf("VDeviceInfos.count", "go", false, "virtual list length differs from VDeviceCount")
				}
			}
		}
	}
	countValues := M{}
	for _, layer := range v.args.selectedLayers() {
		if layer == "hy" {
			if ok(lists[layer]) {
				countValues[layer] = len(state.listed[layer])
			}
		} else {
			countValues[layer] = data(state.counts[layer], "count")
		}
	}
	v.compareRead("read.vcount", countValues, false)
	ordered := []int{}
	for id := range ids {
		ordered = append(ordered, id)
	}
	sort.Ints(ordered)
	v.sources = map[int]map[string]M{}
	for _, id := range ordered {
		if v.ctx.Err() != nil {
			v.incomplete = true
			break
		}
		results := v.readTriplet("vinfo", id, []string{"id", "physical_id", "cus", "memory_total", "memory_used", "container_id"}, []string{"memory_used"})
		v.sources[id] = map[string]M{}
		for _, layer := range v.args.selectedLayers() {
			if !ok(results[layer]) {
				state.complete[layer] = false
				continue
			}
			item := object(results[layer]["data"])
			state.details[layer][id] = item
			v.sources[id][layer] = item
			if layer != "c" && ok(lists[layer]) {
				listed := state.listed[layer][id]
				v.readSelf(fmt.Sprintf("read.%s[%d].list", layer, id), layer, listed != nil && sameIdentity(item, listed), "virtual detail and list must contain the same identity and resources")
			}
		}
		busy := v.readTriplet("vbusy", id, []string{"busy"}, []string{"busy"})
		if v.layerEnabled("go") {
			v.busyEvidence(id, busy["go"])
		}
	}
	if v.layerEnabled("c") {
		state.complete["c"] = ok(state.counts["c"]) && equal(data(state.counts["c"], "count"), len(state.details["c"]))
		if !state.complete["c"] {
			v.incomplete = true
			v.note("read.c.enumeration", "WARN", fmt.Sprintf("configuration/list candidates yielded %d valid unique C IDs; C total is %v; required enumeration is incomplete", len(state.details["c"]), data(state.counts["c"], "count")))
		}
	}
	identityValues := M{}
	for _, layer := range v.args.selectedLayers() {
		if !state.complete[layer] {
			continue
		}
		source := state.listed[layer]
		if layer == "c" {
			source = state.details[layer]
		}
		identityValues[layer] = sortedIDs(source)
	}
	v.compareRead("read.virtual_ids", identityValues, false)
	if len(ordered) == 0 {
		v.note("read.single-vHCU APIs", "SKIP", "no discovered vHCU; per-vHCU APIs were not exercised")
	}
	return state
}

func (v *Verifier) readSelf(name, layer string, good bool, reason string) {
	v.checks = append(v.checks, M{"name": name, "status": verdict(good), "reason": reason, "scope": "single", "participants": []string{layer}, "self_check": true})
}
func (v *Verifier) readByPhysical(state *selectedSnapshot, id int) {
	r := v.readCall("go", "vbyphysical", id)
	if !ok(r) {
		return
	}
	if state.complete["go"] {
		expected := onPhysical(state.details["go"], id)
		v.readSelf(fmt.Sprintf("VDeviceByDvInd[%d]", id), "go", reflect.DeepEqual(ints(data(r, "ids")), expected) && equal(data(r, "count"), len(expected)), fmt.Sprintf("Go raw virtual details identify %v", expected))
	}
	for _, field := range []string{"count", "ids"} {
		values := M{"go": data(r, field)}
		for _, layer := range []string{"hy", "c"} {
			if v.layerEnabled(layer) && state.complete[layer] {
				expected := onPhysical(state.details[layer], id)
				if field == "count" {
					values[layer] = len(expected)
				} else {
					values[layer] = expected
				}
			}
		}
		v.compareRead(fmt.Sprintf("VDeviceByDvInd[%d].%s", id, field), values, false)
	}
}

func (v *Verifier) readComposite(op string, state *selectedSnapshot, id int) {
	r := v.readCall("go", op, id)
	if !ok(r) {
		return
	}
	list := records(r["data"])
	required := v.physicalIDs
	if op == "physical" {
		required = []int{id}
	}
	v.readSelf(op+".physical-records", "go", reflect.DeepEqual(listIDs(list), required), fmt.Sprintf("expected physical IDs %v", required))
	for _, item := range list {
		physical := integer(item["id"])
		if state.complete["go"] {
			expected := onPhysical(state.details["go"], physical)
			good := equal(item["count"], len(expected))
			if op != "deviceinfos" {
				good = good && reflect.DeepEqual(ints(item["ids"]), expected)
			}
			v.readSelf(fmt.Sprintf("%s[%d]", op, physical), "go", good, fmt.Sprintf("Go raw virtual details identify %v", expected))
		}
		for _, field := range []string{"count", "ids"} {
			if op == "deviceinfos" && field == "ids" {
				continue
			}
			values := M{"go": item[field]}
			for _, layer := range []string{"hy", "c"} {
				if v.layerEnabled(layer) && state.complete[layer] {
					expected := onPhysical(state.details[layer], physical)
					if field == "count" {
						values[layer] = len(expected)
					} else {
						values[layer] = expected
					}
				}
			}
			v.compareRead(fmt.Sprintf("%s[%d].%s", op, physical, field), values, false)
		}
		if op == "deviceinfos" {
			continue
		}
		v.compareRead(fmt.Sprintf("%s[%d].max", op, physical), M{"c": data(v.maximum, "count"), "go": item["max"]}, false)
		refs := v.physicalRefs[physical]
		bdfs := M{"hy": data(refs["hy"], "bdf"), "c": data(refs["c"], "bdf"), "go": item["bdf"]}
		v.compareRead(fmt.Sprintf("%s[%d].bdf", op, physical), bdfs, false)
		if ok(refs["go"]) {
			v.readSelf(fmt.Sprintf("%s[%d].Go-bdf", op, physical), "go", equal(item["bdf"], data(refs["go"], "bdf")), "composite BDF must match PicBusInfo")
		}
		for _, virtual := range records(item["vdevices"]) {
			vid := integer(virtual["id"])
			if state.complete["go"] {
				v.readSelf(fmt.Sprintf("%s[%d].Go-identity", op, vid), "go", sameIdentity(state.details["go"][vid], virtual), "composite virtual identity must match VDeviceSingleInfo")
			}
			for _, field := range []string{"physical_id", "cus", "memory_total", "memory_used", "container_id"} {
				values := M{"go": virtual[field]}
				for _, layer := range []string{"hy", "c"} {
					values[layer] = state.details[layer][vid][field]
				}
				v.compareRead(fmt.Sprintf("%s[%d].%s", op, vid, field), values, field == "memory_used")
			}
			virtualBDFs := M{"hy": bdfs["hy"], "c": bdfs["c"], "go": virtual["bdf"]}
			v.compareRead(fmt.Sprintf("%s[%d].virtual_bdf", op, vid), virtualBDFs, false)
			v.readSelf(fmt.Sprintf("%s[%d].parent-bdf", op, vid), "go", equal(virtual["bdf"], item["bdf"]), "virtual BDF must match its parent physical BDF")
		}
	}
}
