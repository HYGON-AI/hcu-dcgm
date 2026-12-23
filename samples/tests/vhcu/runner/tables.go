// Copyright (c) 2026 Hygon Information Technology Co., Ltd.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode"
)

func tableOperation(op string) string {
	labels := map[string]string{
		"build": "检测程序编译", "Init": "Go 接口初始化", "ShutDown": "Go 接口关闭",
		"help": "命令帮助", "version": "命令版本", "count": "物理卡数量", "rsmi_count": "RSMI 设备数量",
		"pinfo": "物理卡资源", "remaining": "剩余资源", "pbusy": "物理卡利用率", "bdf": "物理卡 PCI 地址",
		"vcount": "虚拟卡数量", "max": "虚拟卡数量上限", "vlist": "虚拟卡列表", "vinfo": "虚拟卡资源", "vbusy": "虚拟卡利用率",
		"encryption": "加密状态", "encrypt": "设置加密状态", "create": "创建临时虚拟卡", "update": "更新虚拟卡资源",
		"destroy": "销毁虚拟卡", "destroy_all": "批量销毁虚拟卡", "cycle": "虚拟卡启停",
		"vbyphysical": "所属虚拟卡", "physical": "单卡组合信息", "all": "全部组合信息", "deviceinfos": "设备列表组合信息",
	}
	if label := labels[op]; label != "" {
		return label
	}
	return "检查项（" + op + "）"
}

func tableField(name string) string {
	labels := map[string]string{
		"id": "设备编号", "physical_id": "所属物理卡", "cus": "计算单元数", "memory_total": "总显存", "memory_used": "已用显存",
		"remaining_cus": "剩余计算单元数", "remaining_memory": "剩余显存", "container_id": "容器编号", "busy": "利用率",
		"count": "数量", "enabled": "加密状态", "bdf": "PCI 地址", "virtual_bdf": "虚拟卡 PCI 地址", "max": "虚拟卡数量上限", "ids": "设备编号列表",
	}
	if label := labels[name]; label != "" {
		return label
	}
	return name
}

func tableLayer(layer string) string {
	if label := map[string]string{"hy": "HY", "c": "C", "go": "Go"}[layer]; label != "" {
		return label
	}
	return layer
}

func tableDevice(op string, id any) string {
	switch op {
	case "pinfo", "pbusy", "remaining", "bdf", "physical", "vbyphysical", "create", "destroy_all":
		return "物理卡 " + text(id)
	case "vinfo", "vbusy", "update", "destroy", "cycle":
		return "虚拟卡 " + text(id)
	}
	return "全局"
}

func tableStatus(status string) string {
	if label := map[string]string{"PASS": "正常", "FAIL": "失败", "SKIP": "未执行", "N/A": "不适用", "WARN": "需确认"}[status]; label != "" {
		return label
	}
	return "未执行"
}

func tablePreparation(op string) bool { return op == "build" || op == "Init" || op == "ShutDown" }

func tableGroup(op string) int {
	switch op {
	case "pinfo", "pbusy", "remaining", "bdf", "create", "destroy_all":
		return 1
	case "vinfo", "vbusy", "update", "destroy", "cycle":
		return 2
	case "vbyphysical", "physical", "all", "deviceinfos":
		return 3
	}
	return 0
}

func tableArgv(value any) []string {
	switch args := value.(type) {
	case []string:
		return args
	case []any:
		out := make([]string, 0, len(args))
		for _, arg := range args {
			out = append(out, text(arg))
		}
		return out
	}
	return nil
}

func tableCommand(args []string) string {
	quoted := make([]string, len(args))
	for i, arg := range args {
		if arg == "" || strings.ContainsAny(arg, " \t\n'\"\\$;&|*?()[]{}<>`") {
			quoted[i] = "'" + strings.ReplaceAll(arg, "'", "'\\''") + "'"
		} else {
			quoted[i] = arg
		}
	}
	return strings.Join(quoted, " ")
}

func (v *Verifier) tableCall(r M) string {
	layer, op := text(r["layer"]), text(r["operation"])
	request := object(r["request"])
	id := r["id"]
	if request["id"] != nil {
		id = request["id"]
	}
	cus, mem := request["cus"], request["mem"]
	if cus == nil {
		cus = r["cus"]
	}
	if mem == nil {
		mem = r["mem"]
	}
	if op == "build" || layer == "hy" {
		if command := tableArgv(r["command"]); len(command) > 0 {
			return tableCommand(command)
		}
		if op == "build" {
			return "检测程序编译（命令见详细报告）"
		}
		command, _ := v.hyCommand(op, integer(id), integer(cus), integer(mem))
		if len(command) > 0 {
			if command[0] == "" {
				command[0] = "hy-smi"
			}
			return tableCommand(command)
		}
		return "无对应命令或字段"
	}
	cAPI, goAPI := apiNames(op)
	api := cAPI
	if layer == "go" {
		api = goAPI
	}
	if api == "" {
		return "无对应接口（" + op + "）"
	}
	args := ""
	switch op {
	case "pinfo", "vinfo", "remaining", "pbusy", "vbusy", "bdf", "vbyphysical", "physical", "destroy", "destroy_all":
		args = text(id)
	case "create":
		args = fmt.Sprintf("%v, 1, [%s], [%s]", id, tableInput(cus), tableInput(mem))
	case "update":
		args = fmt.Sprintf("%v, %s, %s", id, tableInput(cus), tableInput(mem))
	case "encrypt":
		args = fmt.Sprint(integer(id) != 0)
	case "cycle":
		names := strings.Split(api, " / ")
		return fmt.Sprintf("%s(%v) / %s(%v)", names[0], id, names[1], id)
	}
	return api + "(" + args + ")"
}

func tableInput(value any) string {
	if value == nil {
		return "参数未记录"
	}
	return text(value)
}

// Keep raw diagnostics in the detailed report. These descriptions identify the
// observed failure, without inferring a driver root cause or a Go status code.
func tableError(r M) string {
	s := strings.ToLower(text(r["error"]))
	switch {
	case strings.Contains(s, "timeout"), strings.Contains(s, "timed out"):
		if r["operation"] == "Init" {
			return "初始化超时"
		}
		return "调用超时"
	case strings.Contains(s, "interrupt"), strings.Contains(s, "context canceled"):
		return "测试中断"
	case strings.Contains(s, "virtual device information"):
		return "查询虚拟设备信息失败"
	case strings.Contains(s, "does not initialize"), strings.Contains(s, "not initialized"):
		return "设备管理运行环境未初始化"
	case strings.Contains(s, "build unavailable"), strings.Contains(s, "process unavailable"):
		return "检测程序不可用，接口未调用"
	case strings.Contains(s, "no equivalent"), strings.Contains(s, "does not expose"), strings.Contains(s, "field absent"):
		return "此层不提供对应命令或字段"
	case strings.Contains(s, "required"), strings.Contains(s, "absent"), strings.Contains(s, "missing"), strings.Contains(s, "json"), strings.Contains(s, "record"):
		return "返回数据缺失或格式不完整"
	case strings.Contains(s, "permission denied"):
		return "访问权限不足"
	case strings.Contains(s, "no such file"), strings.Contains(s, "not found"):
		return "所需文件或程序不存在"
	case strings.Contains(s, "worker exited"):
		return "Go 检测进程提前退出"
	case r["operation"] == "build":
		return "检测程序编译失败"
	case r["status"] == "SKIP":
		return "前置条件未满足，接口未调用"
	case r["status"] == "N/A":
		return "此层无对应项"
	}
	return "接口调用失败"
}

func tableValue(value any) string {
	if value == nil {
		return "无结果"
	}
	if b, ok := value.(bool); ok {
		if b {
			return "启用"
		}
		return "禁用"
	}
	return clean(text(value))
}

func tableSuccess(r M) string {
	if r["fallback_error"] != nil {
		return "利用率 0（查询失败，使用默认值）"
	}
	op := text(r["operation"])
	if op == "help" || op == "version" {
		return "已取得" + tableOperation(op)
	}
	if tablePreparation(op) {
		return "已完成"
	}
	if list, valid := r["data"].([]M); valid {
		return fmt.Sprintf("%d 条记录", len(list))
	}
	if list, valid := r["data"].([]any); valid {
		return fmt.Sprintf("%d 条记录", len(list))
	}
	values := object(r["data"])
	parts := []string{}
	for _, key := range []string{"count", "cus", "memory_total", "remaining_cus", "remaining_memory", "busy", "bdf", "enabled", "ids"} {
		// Go resource structs also contain zero-valued utilisation and an empty
		// BDF when those fields were never queried by this API.
		if key == "busy" && op != "pbusy" && op != "vbusy" || key == "bdf" && op != "bdf" {
			continue
		}
		if values[key] != nil {
			parts = append(parts, tableField(key)+" "+tableValue(values[key]))
		}
	}
	if len(parts) == 0 {
		return "调用成功"
	}
	return strings.Join(parts, "；")
}

func (v *Verifier) executionTable() string {
	selected := v.args.selectedLayers()
	preparation, business := [][]string{}, [][]string{}
	rows := append([]M{}, v.calls...)
	sort.SliceStable(rows, func(i, j int) bool {
		return tableGroup(text(rows[i]["operation"])) < tableGroup(text(rows[j]["operation"]))
	})
	issues := map[MKey]string{}
	failure := 0
	for _, r := range v.calls {
		if r["status"] == "FAIL" {
			failure++
			issue := text(r["issue_id"])
			if issue == "" {
				issue = fmt.Sprintf("E%03d", failure)
			}
			issues[tableRecordKey(r)] = issue
		}
	}
	for _, r := range rows {
		layer, op := text(r["layer"]), text(r["operation"])
		if !contains(selected, layer) {
			continue
		}
		detail := tableSuccess(r)
		if r["status"] != "PASS" {
			detail = tableError(r)
			if layer == "c" && field(r["probe"], "code") != nil {
				detail += fmt.Sprintf("；C 状态码 %v", field(r["probe"], "code"))
			}
			if issue := issues[tableRecordKey(r)]; issue != "" {
				detail += "；" + issue
			}
		}
		if callID := text(r["call_id"]); callID != "" {
			detail += "；" + callID
		}
		row := []string{tableOperation(op), tableDevice(op, r["id"]), tableLayer(layer), v.tableCall(r), tableStatus(text(r["status"])), detail}
		if tablePreparation(op) {
			preparation = append(preparation, row)
		} else {
			business = append(business, row)
		}
	}
	headers := []string{"检查项", "设备", "层", "实际命令或接口", "结果", "说明"}
	var b strings.Builder
	if len(preparation) > 0 {
		b.WriteString("准备结果（编译、初始化和关闭，不计入业务接口统计）\n")
		b.WriteString(renderNaturalTable(headers, preparation, []int{20, 12, 4, 58, 8, 36}))
		b.WriteByte('\n')
	}
	b.WriteString("测试执行表\n")
	if len(business) == 0 {
		b.WriteString("未执行业务接口；请查看准备结果与覆盖提示。\n")
	} else {
		b.WriteString(renderNaturalTable(headers, business, []int{20, 12, 4, 58, 8, 36}))
	}
	return b.String()
}

// Maps cannot be keys. The pointer identity is used only during rendering, so
// repeated calls with identical operation/device/error still keep separate rows.
type MKey string

func tableRecordKey(r M) MKey { return MKey(fmt.Sprintf("%p", r)) }

var tableIndexedCheck = regexp.MustCompile(`^([^\[]+)\[(\d+)\](?:\.(.*))?$`)

func tableCheckName(name string) (label, device, op, suffix string) {
	if m := tableIndexedCheck.FindStringSubmatch(name); m != nil {
		op, suffix = m[1], m[3]
		if op == "VDeviceByDvInd" {
			op = "vbyphysical"
		}
		device = tableDevice(op, m[2])
		if op == "read" || strings.Contains(suffix, "list.") || op == "VDeviceInfos" {
			device = "虚拟卡 " + m[2]
		}
		if op == "physical" || op == "all" || op == "deviceinfos" {
			switch suffix {
			case "physical_id", "cus", "memory_total", "memory_used", "container_id", "virtual_bdf":
				device = "虚拟卡 " + m[2]
			default:
				device = "物理卡 " + m[2]
			}
		}
		if suffix != "" {
			parts := strings.Split(suffix, ".")
			key := parts[len(parts)-1]
			label = tableField(key)
			if label == key {
				label = name
			}
			if key == "count" && (op == "count" || op == "vcount" || op == "rsmi_count" || op == "max") {
				label = tableOperation(op)
			}
		} else {
			label = tableOperation(op)
		}
		return
	}
	op, suffix, device = name, "", "全局"
	switch name {
	case "physical.count", "count":
		label, op = "物理卡数量", "count"
	case "read.vcount", "vcount":
		label, op = "虚拟卡数量", "vcount"
	case "read.virtual_ids":
		label, op = "虚拟卡编号列表", "vlist"
	default:
		parts := strings.Split(name, ".")
		op = parts[0]
		if len(parts) > 1 && parts[len(parts)-1] == "vcount" {
			label, op = "虚拟卡数量", "vcount"
		} else {
			label = name
		}
	}
	return
}

func tableParticipants(r M, selected []string) []string {
	participants := []string{}
	explicit, provided := r["participants"]
	for _, layer := range selected {
		if provided && contains(tableArgv(explicit), layer) || !provided && readFieldSupported(text(r["name"]), layer) {
			participants = append(participants, layer)
		}
	}
	return participants
}

// A failed call's default-valued payload must never look like measured data.
func (v *Verifier) tableComparisonValue(check M, layer, op, device string) string {
	participants := tableParticipants(check, v.args.selectedLayers())
	if !contains(participants, layer) {
		return "不提供"
	}
	callCount := len(v.calls)
	if check["call_count"] != nil && integer(check["call_count"]) < callCount {
		callCount = integer(check["call_count"])
	}
	for i := callCount - 1; i >= 0; i-- {
		call := v.calls[i]
		if call["layer"] != layer || call["operation"] != op {
			continue
		}
		if device != "全局" && tableDevice(op, call["id"]) != device {
			continue
		}
		switch call["status"] {
		case "FAIL":
			return "查询失败"
		case "SKIP":
			return "无结果（未执行）"
		case "N/A":
			return "不提供"
		}
		break
	}
	return tableValue(field(check["values"], layer))
}

func (v *Verifier) comparisonTable() string {
	selected := v.args.selectedLayers()
	if len(selected) < 2 {
		return "本轮为单层测试，未启用跨层比较。\n"
	}
	headers := []string{"检查项/字段", "设备"}
	caps := []int{26, 12}
	for _, layer := range selected {
		headers = append(headers, tableLayer(layer))
		caps = append(caps, 22)
	}
	headers, caps = append(headers, "比较结论"), append(caps, 28)
	rows := [][]string{}
	for _, check := range v.checks {
		if check["values"] == nil {
			continue
		}
		label, device, op, _ := tableCheckName(text(check["name"]))
		row := []string{label, device}
		missing := false
		participants := tableParticipants(check, selected)
		for _, layer := range selected {
			value := v.tableComparisonValue(check, layer, op, device)
			row = append(row, value)
			if contains(participants, layer) && (strings.HasPrefix(value, "无结果") || value == "查询失败" || value == "不提供") {
				missing = true
			}
		}
		conclusion := "无法比较"
		switch {
		case len(participants) < 2:
			conclusion = "无对应项"
		case missing:
			conclusion = "无法比较"
		case check["status"] == "PASS":
			if len(participants) == 3 && len(selected) == 3 && check["scope"] != "two-way" {
				conclusion = "三方一致"
			} else {
				labels := []string{}
				for _, layer := range participants {
					labels = append(labels, tableLayer(layer))
				}
				conclusion = strings.Join(labels, "↔") + " 一致"
			}
		case check["status"] == "FAIL":
			conclusion = "不一致"
		case check["status"] == "WARN":
			conclusion = "动态差异"
		}
		if issue := text(check["issue_id"]); issue != "" {
			conclusion += "；" + issue
		}
		rows = append(rows, append(row, conclusion))
	}
	if len(rows) == 0 {
		return "对应结果表\n本轮无可比较的返回字段；请查看执行结果与覆盖提示。\n"
	}
	return "对应结果表\n" + renderNaturalTable(headers, rows, caps)
}

func naturalRuneWidth(r rune) int {
	if unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Me, r) || r == '\u200d' {
		return 0
	}
	if r >= 0x1100 && (r <= 0x115f || r >= 0x2329 && r <= 0x232a || r >= 0x2e80 && r <= 0xa4cf || r >= 0xac00 && r <= 0xd7a3 || r >= 0xf900 && r <= 0xfaff || r >= 0xfe10 && r <= 0xfe19 || r >= 0xfe30 && r <= 0xfe6f || r >= 0xff01 && r <= 0xff60 || r >= 0xffe0 && r <= 0xffe6 || r >= 0x1f300 && r <= 0x1faff || r >= 0x20000 && r <= 0x3fffd) {
		return 2
	}
	return 1
}

func naturalWidth(s string) int {
	width := 0
	for _, r := range s {
		width += naturalRuneWidth(r)
	}
	return width
}

// Break Chinese prose at character boundaries and commands at whitespace. A
// public function name or command flag remains an intact, searchable token.
func wrapNaturalCell(s string, limit int) []string {
	s = strings.ReplaceAll(clean(s), "|", "∣")
	lines := []string{}
	for _, paragraph := range strings.Split(s, "\n") {
		line, token := "", ""
		flush := func() {
			if token == "" {
				return
			}
			if naturalWidth(line+token) > limit && strings.TrimSpace(line) != "" {
				lines = append(lines, strings.TrimSpace(line))
				line = ""
			}
			line += token
			token = ""
		}
		for _, r := range paragraph {
			if unicode.IsSpace(r) {
				flush()
				if line != "" && !strings.HasSuffix(line, " ") {
					line += " "
				}
			} else if naturalRuneWidth(r) == 2 {
				flush()
				token = string(r)
				flush()
			} else {
				token += string(r)
			}
		}
		flush()
		lines = append(lines, strings.TrimSpace(line))
	}
	return lines
}

func renderNaturalTable(headers []string, rows [][]string, caps []int) string {
	all := append([][]string{headers}, rows...)
	wrapped := make([][][]string, len(all))
	widths := make([]int, len(headers))
	for i, row := range all {
		wrapped[i] = make([][]string, len(headers))
		for col := range headers {
			value := ""
			if col < len(row) {
				value = row[col]
			}
			wrapped[i][col] = wrapNaturalCell(value, caps[col])
			for _, line := range wrapped[i][col] {
				if width := naturalWidth(line); width > widths[col] {
					widths[col] = width
				}
			}
		}
	}
	var b strings.Builder
	for i, row := range wrapped {
		height := 1
		for _, cell := range row {
			if len(cell) > height {
				height = len(cell)
			}
		}
		for line := 0; line < height; line++ {
			b.WriteByte('|')
			for col, cell := range row {
				value := ""
				if line < len(cell) {
					value = cell[line]
				}
				b.WriteString(" " + value + strings.Repeat(" ", widths[col]-naturalWidth(value)) + " |")
			}
			b.WriteByte('\n')
		}
		if i == 0 {
			b.WriteByte('|')
			for _, width := range widths {
				b.WriteString(strings.Repeat("-", width+2) + "|")
			}
			b.WriteByte('\n')
		}
	}
	return b.String()
}
