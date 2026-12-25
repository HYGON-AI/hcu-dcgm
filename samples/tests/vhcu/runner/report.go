// Copyright (c) 2026 Hygon Information Technology Co., Ltd.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Names are the actual public boundary used by each independent probe.
func apiNames(op string) (string, string) {
	names := map[string][2]string{
		"count": {"dmiGetDeviceCount", "DeviceCount"}, "vcount": {"dmiGetVDeviceCount", "VDeviceCount"}, "max": {"dmiGetMaxVDeviceCount", ""},
		"pinfo": {"dmiGetDeviceInfo", "GetDeviceInfo"}, "vinfo": {"dmiGetVDeviceInfo", "VDeviceSingleInfo"}, "vlist": {"dmiGetVDeviceInfo", "VDeviceInfos"},
		"remaining": {"dmiGetDeviceRemainingInfo", "DeviceRemainingInfo"}, "pbusy": {"dmiGetDevBusyPercent", "HCUUse"}, "vbusy": {"dmiGetVDevBusyPercent", "VDevBusyPercent"},
		"encryption": {"dmiGetEncryptionVMStatus", "EncryptionVMStatus"}, "encrypt": {"dmiSetEncryptionVMStatus", "SetEncryptionVMStatus"},
		"create": {"dmiCreateVDevices", "CreateVDevices"}, "update": {"dmiUpdateSingleVDevice", "UpdateSingleVDevice"},
		"destroy": {"dmiDestroySingleVDevice", "DestroySingleVDevice"}, "destroy_all": {"dmiDestroyVDevices", "DestroyVDevice"},
		"cycle":      {"dmiStartVDevice / dmiStopVDevice", "StartVDevice / StopVDevice"},
		"rsmi_count": {"rsmi_num_monitor_devices", "NumMonitorDevices"}, "bdf": {"rsmi_dev_pci_id_get", "PicBusInfo"},
		"vbyphysical": {"dmiGetVDeviceInfo", "VDeviceByDvInd"}, "physical": {"", "GetDeviceByDvInd"}, "all": {"", "AllDeviceInfos"}, "deviceinfos": {"", "DeviceInfos"},
		"Init": {"", "Init"}, "ShutDown": {"", "ShutDown"},
	}
	entry := names[op]
	return entry[0], entry[1]
}

// Keep the readable report sufficient for triage without opening JSON first.
// Original output remains in raw files; a successful Go worker call has no
// independent process exit code, so nil values are retained rather than invented.
func (v *Verifier) evidenceMarkdown() string {
	var b strings.Builder
	b.WriteString("\n## 失败调用详细证据\n\n")
	found := false
	for _, r := range v.calls {
		if r["status"] != "FAIL" {
			continue
		}
		found = true
		fmt.Fprintf(&b, "### %s / %s：%s\n\n", r["issue_id"], r["call_id"], callLabel(text(r["operation"]), r["id"]))
		evidence := M{"call_id": r["call_id"], "issue_id": r["issue_id"], "layer": r["layer"], "operation": r["operation"], "id": r["id"], "actual_call": v.tableCall(r), "request": r["request"], "command": r["command"], "status": r["status"], "error": r["error"], "c_status_code": field(r["probe"], "code"), "process_exit_code": r["returncode"], "signal": r["signal"], "elapsed_s": r["elapsed_s"], "stdout_file": r["stdout_file"], "stderr_file": r["stderr_file"]}
		limit := v.args.Timeout
		switch r["operation"] {
		case "build":
			limit = v.args.BuildTimeout
		case "Init":
			limit = v.args.GoTimeout
		}
		evidence["timeout_limit_s"] = limit
		encoded, _ := json.MarshalIndent(evidence, "", "  ")
		fmt.Fprintf(&b, "```json\n%s\n```\n\n", encoded)
	}
	if !found {
		b.WriteString("没有失败调用；字段差异及覆盖提示见前文。\n")
	}
	if !v.layerEnabled("c") && !v.layerEnabled("go") {
		return b.String()
	}
	b.WriteString("\n## C 头文件原型\n\n执行表仅展示输入参数，省略输出指针；以下为本轮项目头文件的完整声明。`dmiInitDevice` 未纳入测试，Go `Init` 不等于调用它。\n\n")
	declaration := regexp.MustCompile(`(?m)^(?:dmiStatus\s+dmi\w+|rsmi_status_t\s+(?:rsmi_num_monitor_devices|rsmi_dev_pci_id_get))\s*\([^;]*\);`)
	for _, name := range []string{"dmi_virtual.h", "rocm_smi.h"} {
		source, err := os.ReadFile(filepath.Join(v.root, "pkg/dcgm/include", name))
		if err != nil {
			fmt.Fprintf(&b, "%s：无法读取声明（%v）。\n\n", name, err)
			continue
		}
		fmt.Fprintf(&b, "%s：\n\n```c\n", name)
		for _, match := range declaration.FindAllString(string(source), -1) {
			b.WriteString(strings.Join(strings.Fields(match), " ") + "\n")
		}
		b.WriteString("```\n\n")
	}
	return b.String()
}

func (v *Verifier) failureDetails() []M {
	out := []M{}
	for _, r := range v.calls {
		if r["status"] != "FAIL" {
			continue
		}
		cAPI, goAPI := apiNames(text(r["operation"]))
		if r["layer"] != "go" {
			goAPI = ""
		}
		failure := M{"kind": "call", "layer": r["layer"], "operation": r["operation"], "id": r["id"], "c_api": cAPI, "go_api": goAPI, "code": field(r["probe"], "code"), "error": r["error"], "stdout_file": r["stdout_file"], "stderr_file": r["stderr_file"], "issue_id": r["issue_id"], "call_id": r["call_id"]}
		out = append(out, failure)
	}
	for _, r := range v.checks {
		if r["status"] == "FAIL" {
			out = append(out, M{"kind": "check", "name": r["name"], "error": r["reason"], "values": r["values"], "issue_id": r["issue_id"]})
		}
	}
	return out
}

func (v *Verifier) statusCounts() M {
	counts := func(rows []M) M {
		out := M{"PASS": 0, "FAIL": 0, "WARN": 0, "SKIP": 0, "N/A": 0}
		for _, r := range rows {
			k := text(r["status"])
			out[k] = integer(out[k]) + 1
		}
		return out
	}
	return M{"calls": counts(v.calls), "checks": counts(v.checks)}
}

func (v *Verifier) summaryText(overall string, verified int, failures []M) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Scope: vHCU %s | Mode: %s\nOverall: %s | Three-way field checks passed: %d\n", strings.Join(v.args.selectedLayers(), "/"), v.meta["mode"], overall, verified)
	counts := v.statusCounts()
	for _, entry := range []struct{ key, label string }{{"calls", "Calls"}, {"checks", "Checks"}} {
		c := object(counts[entry.key])
		fmt.Fprintf(&b, "%s: PASS=%v FAIL=%v WARN=%v SKIP=%v N/A=%v\n", entry.label, c["PASS"], c["FAIL"], c["WARN"], c["SKIP"], c["N/A"])
	}
	if len(failures) == 0 {
		b.WriteString("Failures: none. Review SKIP/N/A and coverage before acceptance.\n")
	} else {
		fmt.Fprintf(&b, "Failures requiring investigation: %d\n", len(failures))
		for _, f := range failures {
			if f["issue_id"] != nil {
				fmt.Fprintf(&b, "[%s] ", f["issue_id"])
			}
			if f["kind"] == "check" {
				fmt.Fprintf(&b, "- CHECK %s: %v %v\n", f["name"], f["error"], f["values"])
				continue
			}
			fmt.Fprintf(&b, "- %s %s id=%v", f["layer"], f["operation"], f["id"])
			if text(f["go_api"]) != "" {
				fmt.Fprintf(&b, " | Go=%s", f["go_api"])
			}
			if text(f["c_api"]) != "" {
				fmt.Fprintf(&b, " | C=%s", f["c_api"])
			}
			if f["code"] != nil {
				fmt.Fprintf(&b, " | code=%v", f["code"])
			}
			fmt.Fprintf(&b, "\n  %s\n", strings.ReplaceAll(text(f["error"]), "\n", " "))
			for _, key := range []string{"stdout_file", "stderr_file"} {
				if text(f[key]) != "" {
					fmt.Fprintf(&b, "  %s: %s\n", key, f[key])
				}
			}
		}
	}
	b.WriteString("This report covers vHCU only; it is not full DCGM compatibility certification.\n")
	return b.String()
}
