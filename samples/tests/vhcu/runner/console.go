// Copyright (c) 2026 Hygon Information Technology Co., Ltd.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
)

func modeLabel(write bool) string {
	if write {
		return "写入测试"
	}
	return "只读模式"
}

func callLabel(op string, id any) string {
	labels := map[string]string{
		"build": "检测程序编译失败", "Init": "Go 接口初始化失败", "ShutDown": "Go 接口关闭失败",
		"help": "HY 命令帮助读取失败", "version": "HY 版本读取失败", "count": "物理设备数量查询失败", "rsmi_count": "RSMI 设备数量查询失败",
		"vcount": "虚拟设备数量查询失败", "max": "虚拟设备数量上限查询失败", "vlist": "虚拟设备列表查询失败",
		"encryption": "加密状态查询失败", "encrypt": "加密状态设置失败", "all": "设备汇总信息查询失败", "deviceinfos": "设备列表查询失败",
	}
	if label := labels[op]; label != "" {
		return label
	}
	physical := map[string]string{"pinfo": "资源查询失败", "pbusy": "利用率查询失败", "remaining": "剩余资源查询失败", "bdf": "PCI 地址查询失败", "physical": "汇总信息查询失败", "vbyphysical": "所属虚拟卡查询失败", "create": "临时虚拟卡创建失败", "destroy_all": "虚拟卡批量销毁失败"}
	if label := physical[op]; label != "" {
		return fmt.Sprintf("物理卡 %v：%s", id, label)
	}
	virtual := map[string]string{"vinfo": "资源查询失败", "vbusy": "利用率查询失败", "update": "资源更新失败", "destroy": "销毁失败", "cycle": "启停失败"}
	if label := virtual[op]; label != "" {
		return fmt.Sprintf("虚拟卡 %v：%s", id, label)
	}
	return fmt.Sprintf("%s 检查失败（设备 %v）", op, id)
}

func checkLabel(f M) string {
	name := text(f["name"])
	match := regexp.MustCompile(`^(vinfo|pinfo|remaining)\[(\d+)\]\.(\w+)$`).FindStringSubmatch(name)
	if match != nil {
		kind := "物理卡"
		if match[1] == "vinfo" {
			kind = "虚拟卡"
		}
		field := map[string]string{"id": "设备编号", "physical_id": "所属物理卡", "cus": "计算单元数", "memory_total": "总显存", "memory_used": "已用显存", "remaining_cus": "剩余计算单元数", "remaining_memory": "剩余显存", "container_id": "容器编号"}[match[3]]
		if field != "" {
			return fmt.Sprintf("%s %s：%s比对不一致", kind, match[2], field)
		}
	}
	if strings.Contains(name, "cleanup") || strings.Contains(name, "restor") {
		return "设备或加密状态恢复核验失败（见报告）"
	}
	if name == "runner" {
		return "测试执行异常或中断（见报告）"
	}
	return "结果核对失败：" + name
}

// Group C/Go failures of the same operation and device without changing verdicts.
func consoleFailures(failures []M) []string {
	type group struct {
		label, opID, reason string
		layers, codes, ids  []string
	}
	groups := []group{}
	indices := map[string]int{}
	errorsByOperation := map[string]map[string]bool{}
	for _, f := range failures {
		if f["kind"] == "check" {
			groups = append(groups, group{label: checkLabel(f)})
			continue
		}
		opID := fmt.Sprintf("%v:%v", f["operation"], f["id"])
		reason := strings.TrimSpace(text(f["error"]))
		// Go wraps the same C error with its function name. Strip only that prefix.
		if api := text(f["c_api"]); api != "" {
			reason = strings.TrimPrefix(reason, "Error "+api+": ")
		}
		key := opID + ":" + reason
		if reason == "" {
			key += ":" + text(f["layer"])
		}
		if errorsByOperation[opID] == nil {
			errorsByOperation[opID] = map[string]bool{}
		}
		errorsByOperation[opID][key] = true
		index, found := indices[key]
		if !found {
			index = len(groups)
			indices[key] = index
			groups = append(groups, group{label: callLabel(text(f["operation"]), f["id"]), opID: opID, reason: reason})
		}
		g := &groups[index]
		if id := text(f["issue_id"]); id != "" && !contains(g.ids, id) {
			g.ids = append(g.ids, id)
		}
		layer := map[string]string{"hy": "HY 命令", "c": "C", "go": "Go"}[text(f["layer"])]
		if layer == "" {
			layer = text(f["layer"])
		}
		if !contains(g.layers, layer) {
			g.layers = append(g.layers, layer)
		}
		if f["code"] != nil {
			code := fmt.Sprintf("%s 状态码 %v", layer, f["code"])
			if !contains(g.codes, code) {
				g.codes = append(g.codes, code)
			}
		}
	}
	out := []string{}
	for _, g := range groups {
		details := []string{}
		if len(g.layers) > 0 {
			details = append(details, strings.Join(g.layers, "、"))
		}
		details = append(details, g.codes...)
		if len(errorsByOperation[g.opID]) > 1 && g.reason != "" {
			reason := []rune(strings.Join(strings.Fields(g.reason), " "))
			if len(reason) > 100 {
				reason = append(reason[:100], '…')
			}
			details = append(details, string(reason))
		}
		line := g.label
		if len(g.ids) > 0 {
			line = "[" + strings.Join(g.ids, ",") + "] " + line
		}
		if len(details) > 0 {
			line += "（" + strings.Join(details, "；") + "）"
		}
		out = append(out, line)
	}
	return out
}
func contains(items []string, want string) bool {
	for _, s := range items {
		if s == want {
			return true
		}
	}
	return false
}

func (v *Verifier) consoleText(overall string, verified int, failures []M, exitCode int) string {
	verdict := map[string]string{"PASS": "通过", "FAIL": "发现异常", "PARTIAL": "部分完成", "INCOMPLETE": "未完成"}[overall]
	if verdict == "" {
		verdict = overall
	}
	var b strings.Builder
	fmt.Fprintf(&b, "测试完成：%s（%s）\n", verdict, modeLabel(v.args.Write))
	labels := []string{}
	for _, layer := range v.args.selectedLayers() {
		labels = append(labels, map[string]string{"hy": "HY 命令", "c": "C 接口", "go": "Go 接口"}[layer])
	}
	fmt.Fprintf(&b, "测试范围：%s\n", strings.Join(labels, " + "))
	comparisonFailures := 0
	for _, c := range v.checks {
		if c["status"] == "FAIL" && c["values"] != nil {
			comparisonFailures++
		}
	}
	twoWay := 0
	for _, c := range v.checks {
		if ok(c) && c["values"] != nil && c["scope"] == "two-way" {
			twoWay++
		}
	}
	switch len(v.args.selectedLayers()) {
	case 1:
		b.WriteString("跨层比较：未启用（单层测试）\n")
	case 2:
		fmt.Fprintf(&b, "两方字段比对：%d 项一致，%d 项不一致\n", twoWay, comparisonFailures)
	default:
		fmt.Fprintf(&b, "三方字段比对：%d 项一致；两方可比字段：%d 项一致；不一致：%d 项\n", verified, twoWay, comparisonFailures)
	}
	counts := v.statusCounts()
	calls := object(counts["calls"])
	checks := object(counts["checks"])
	passed, failed, preparation := 0, 0, 0
	for _, r := range v.calls {
		if r["operation"] == "build" || r["operation"] == "Init" || r["operation"] == "ShutDown" {
			preparation++
			continue
		}
		if ok(r) {
			passed++
		} else if r["status"] == "FAIL" {
			failed++
		}
	}
	fmt.Fprintf(&b, "命令/接口调用：%d 次正常，%d 次失败；准备记录：%d 次（编译、初始化、关闭）\n", passed, failed, preparation)
	if lines := consoleFailures(failures); len(lines) > 0 {
		b.WriteString("需要排查：\n")
		for i, line := range lines {
			fmt.Fprintf(&b, "  %d. %s\n", i+1, line)
		}
	}
	skippedChecks := 0
	for _, c := range v.checks {
		if c["status"] == "SKIP" && c["scope"] != "single" {
			skippedChecks++
		}
	}
	if integer(calls["SKIP"])+skippedChecks > 0 {
		b.WriteString("覆盖提示：部分项目未执行，详见报告。\n")
	}
	if integer(calls["N/A"])+integer(checks["N/A"]) > 0 {
		b.WriteString("覆盖提示：部分命令或字段没有对等项，详见报告。\n")
	}
	if integer(calls["WARN"])+integer(checks["WARN"]) > 0 {
		b.WriteString("注意：存在动态差异或需确认的结果，详见报告。\n")
	}
	if exitCode == 0 && overall == "PARTIAL" {
		b.WriteString("本轮可比对项已完成，覆盖提示仍需核对。\n")
	}
	b.WriteString(v.consoleFooter(exitCode))
	return b.String()
}

func (v *Verifier) consoleFooter(exitCode int) string {
	reason := map[int]string{0: "本轮检查结束", 1: "发现异常", 2: "测试未完整完成", 130: "测试中断"}[exitCode]
	return fmt.Sprintf("退出码：%d（%s）\n详细报告：%s\n", exitCode, reason, filepath.Join(v.output, "report.md"))
}
