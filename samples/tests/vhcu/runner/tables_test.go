// Copyright (c) 2026 Hygon Information Technology Co., Ltd.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"strings"
	"testing"
	"unicode"
)

type naturalTables interface {
	executionTable() string
	comparisonTable() string
}

func tablesFor(t *testing.T, v *Verifier) naturalTables {
	t.Helper()
	tables, ok := any(v).(naturalTables)
	if !ok {
		t.Fatal("missing natural-language execution and comparison tables")
	}
	return tables
}

func TestExecutionTableShowsActualPublicCallsAndSeparatesPreparation(t *testing.T) {
	v := &Verifier{args: Args{HY: "/opt/hyhal/bin/hy-smi"}, calls: []M{
		{"layer": "go", "operation": "build", "status": "PASS", "command": []string{"go", "build", "-o", "go_probe"}},
		{"layer": "go", "operation": "Init", "status": "PASS"},
		{"layer": "hy", "operation": "vinfo", "id": 37, "status": "PASS", "command": []string{"/custom/hy smi", "virtual", "--vdevice", "37", "--show-vdevice-info"}, "data": M{"cus": 8}},
		{"layer": "c", "operation": "vinfo", "id": 37, "status": "PASS", "data": M{"cus": 8}},
		{"layer": "go", "operation": "vinfo", "id": 37, "status": "PASS", "data": M{"cus": 8}},
		{"layer": "go", "operation": "ShutDown", "status": "PASS"},
	}}
	out := tablesFor(t, v).executionTable()
	for _, want := range []string{"准备结果", "不计入业务接口", "测试执行表", "实际命令或接口", "虚拟卡资源", "虚拟卡 37", "'/custom/hy smi'", "--vdevice 37", "--show-vdevice-info", "dmiGetVDeviceInfo(37)", "VDeviceSingleInfo(37)", "Init()", "ShutDown()", "正常"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Index(out, "ShutDown()") > strings.Index(out, "测试执行表") {
		t.Fatalf("shutdown belongs in preparation/lifecycle results:\n%s", out)
	}
}

func TestExecutionTableExplainsDifferentFailuresWithoutDumpingLogs(t *testing.T) {
	v := &Verifier{calls: []M{
		{"layer": "hy", "operation": "vbusy", "id": 1, "status": "N/A", "error": "CLI does not expose busy in this output"},
		{"layer": "c", "operation": "vbusy", "id": 1, "status": "FAIL", "error": "Failed to query virtual device information.", "probe": M{"code": 12}, "stdout": "FULL STDOUT", "stderr": "FULL STDERR", "stdout_file": "/raw/c.stdout.txt"},
		{"layer": "go", "operation": "vbusy", "id": 1, "status": "FAIL", "error": "Go worker timeout; initialization/API did not finish", "data": M{"busy": 0}},
		{"layer": "go", "operation": "remaining", "id": 2, "status": "SKIP", "error": "Go build unavailable; API was not called"},
	}}
	out := tablesFor(t, v).executionTable()
	for _, want := range []string{"查询虚拟设备信息失败", "C 状态码 12", "调用超时", "失败", "不适用", "未执行", "检测程序不可用"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in:\n%s", want, out)
		}
	}
	for _, unwanted := range []string{"Go 状态码 12", "FULL STDOUT", "FULL STDERR", "/raw/c.stdout.txt", "vbusy", "initialization/API"} {
		if strings.Contains(out, unwanted) {
			t.Fatalf("unexpected %q in default table:\n%s", unwanted, out)
		}
	}
}

func TestComparisonTableTranslatesFieldsAndKeepsMissingValuesMissing(t *testing.T) {
	v := &Verifier{checks: []M{
		{"name": "vinfo[37].cus", "status": "PASS", "values": M{"hy": 8, "c": 8, "go": 8}, "scope": "three-way", "participants": []string{"hy", "c", "go"}},
		{"name": "vbusy[37].busy", "status": "N/A", "values": M{"hy": nil, "c": nil, "go": nil}, "scope": "two-way", "participants": []string{"c", "go"}},
		{"name": "remaining[2].remaining_memory", "status": "FAIL", "values": M{"hy": 10, "c": 11, "go": 10}, "scope": "three-way"},
		{"name": "future-check[8].new-field", "status": "N/A", "values": M{"hy": nil, "c": nil, "go": nil}},
	}}
	out := tablesFor(t, v).comparisonTable()
	for _, want := range []string{"对应结果表", "计算单元数", "虚拟卡 37", "三方一致", "利用率", "不提供", "无结果", "无法比较", "剩余显存", "物理卡 2", "不一致", "future-check[8].new-field"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in:\n%s", want, out)
		}
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "利用率") && strings.Contains(line, "| 0 ") {
			t.Fatalf("missing failed values were rendered as zero: %s", line)
		}
	}
}

func TestExecutionTableAlignsChineseAndWrapsCommandsWithoutTruncation(t *testing.T) {
	v := &Verifier{calls: []M{
		{"layer": "hy", "operation": "create", "id": 2, "status": "PASS", "command": []string{"hy-smi", "virtual", "--device", "2", "--create-vdevices", "1", "--vdevice-compute-units", "8", "--vdevice-memory-size", "1024"}},
		{"layer": "go", "operation": "vinfo", "id": 37, "status": "PASS"},
	}}
	out := tablesFor(t, v).executionTable()
	var columns []int
	rows := 0
	for _, line := range strings.Split(out, "\n") {
		if !strings.HasPrefix(line, "|") {
			continue
		}
		positions, width := []int{}, 0
		for _, r := range line {
			if r == '|' {
				positions = append(positions, width)
			}
			if unicode.Is(unicode.Han, r) || r == '（' || r == '）' || r == '；' || r == '，' {
				width += 2
			} else {
				width++
			}
		}
		if columns == nil {
			columns = positions
		} else if len(columns) != len(positions) {
			t.Fatalf("inconsistent columns: %s", line)
		} else {
			for i := range columns {
				if columns[i] != positions[i] {
					t.Fatalf("Chinese table is not aligned at column %d: %s\n%s", i, line, out)
				}
			}
		}
		rows++
	}
	if rows < 5 || !strings.Contains(out, "--vdevice-memory-size") || !strings.Contains(out, "VDeviceSingleInfo(37)") {
		t.Fatalf("long commands must wrap without losing tokens:\n%s", out)
	}
	if strings.Contains(out, "\x1b") {
		t.Fatal("table contains ANSI control sequences")
	}
}

func TestTablesResourceQueryDoesNotPresentDefaultBusyOrBDFAsMeasured(t *testing.T) {
	r := M{"operation": "vinfo", "status": "PASS", "data": M{"cus": 60, "memory_total": 34351349760, "busy": 0, "bdf": ""}}
	got := tableSuccess(r)
	if strings.Contains(got, "利用率") || strings.Contains(got, "PCI 地址") || !strings.Contains(got, "60") {
		t.Fatalf("resource query presented fields it did not measure: %s", got)
	}
	if got := tableSuccess(M{"operation": "vbusy", "data": M{"busy": 0}}); !strings.Contains(got, "利用率 0") {
		t.Fatalf("successful utilisation query must retain a measured zero: %s", got)
	}
}

func TestTablesOnlyShowSelectedLayers(t *testing.T) {
	for _, tc := range []struct {
		name string
		args Args
		want []string
	}{
		{"hy", Args{SelectHY: true}, []string{"HY"}},
		{"c", Args{SelectC: true}, []string{"C"}},
		{"go", Args{SelectGo: true}, []string{"Go"}},
		{"hy-c", Args{SelectHY: true, SelectC: true}, []string{"HY", "C"}},
		{"hy-go", Args{SelectHY: true, SelectGo: true}, []string{"HY", "Go"}},
		{"c-go", Args{SelectC: true, SelectGo: true}, []string{"C", "Go"}},
		{"all", Args{}, []string{"HY", "C", "Go"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := &Verifier{args: tc.args, calls: []M{
				{"layer": "hy", "operation": "count", "status": "PASS", "data": M{"count": 2}},
				{"layer": "c", "operation": "count", "status": "PASS", "data": M{"count": 2}},
				{"layer": "go", "operation": "count", "status": "PASS", "data": M{"count": 2}},
			}, checks: []M{{"name": "count[0].count", "status": "PASS", "values": M{"hy": 2, "c": 2, "go": 2}}}}
			tables := tablesFor(t, v)
			comparison := tables.comparisonTable()
			if len(tc.want) == 1 {
				if !strings.Contains(comparison, "本轮为单层测试，未启用跨层比较") || strings.Contains(comparison, "|") {
					t.Fatalf("single-layer run should explain omitted comparison:\n%s", comparison)
				}
				return
			}
			for _, line := range strings.Split(comparison, "\n") {
				if strings.Contains(line, "比较结论") {
					cells := strings.Split(line, "|")
					if len(cells) != len(tc.want)+5 {
						t.Fatalf("unselected layer columns remain: %s", line)
					}
					for i, want := range tc.want {
						if strings.TrimSpace(cells[i+3]) != want {
							t.Fatalf("selected columns are not in stable HY/C/Go order: %s", line)
						}
					}
				}
			}
		})
	}
}

func TestTablesShowAPIInputParametersAndNeverInventGoStatusCodes(t *testing.T) {
	v := &Verifier{args: Args{SelectC: true, SelectGo: true}, calls: []M{
		{"layer": "c", "operation": "create", "id": 2, "status": "PASS", "request": M{"id": 2, "cus": 8, "mem": 1024}},
		{"layer": "go", "operation": "update", "id": 37, "status": "PASS", "request": M{"id": 37, "cus": -1, "mem": 2048}},
		{"layer": "c", "operation": "vbusy", "id": 37, "status": "FAIL", "error": "vendor failure alpha", "probe": M{"code": 12}},
		{"layer": "go", "operation": "vbusy", "id": 37, "status": "FAIL", "error": "vendor failure beta", "data": M{"busy": 0}},
	}, checks: []M{{"name": "vbusy[37].busy", "status": "N/A", "scope": "two-way", "participants": []string{"c", "go"}, "values": M{"c": 0, "go": 0}}}}
	tables := tablesFor(t, v)
	out := tables.executionTable()
	for _, want := range []string{"dmiCreateVDevices(2, 1, [8], [1024])", "UpdateSingleVDevice(37, -1, 2048)", "C 状态码 12", "E001", "E002"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing actual API input or distinct error %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "Go 状态码") {
		t.Fatalf("invented status for Go error: %s", out)
	}
	comparison := tables.comparisonTable()
	if strings.Contains(comparison, "| 0 ") || strings.Count(comparison, "查询失败") != 2 {
		t.Fatalf("error-bearing zero values must be hidden: %s", comparison)
	}
}

func TestComparisonTableUsesCapabilityAndComparisonTime(t *testing.T) {
	v := &Verifier{calls: []M{
		{"layer": "c", "operation": "vinfo", "id": 37, "status": "PASS", "data": M{"cus": 8}},
		{"layer": "c", "operation": "vinfo", "id": 37, "status": "FAIL", "error": "timeout"},
	}, checks: []M{
		{"name": "vinfo[37].cus", "status": "PASS", "call_count": 1, "values": M{"hy": 8, "c": 8, "go": 8}},
		{"name": "vinfo[37].memory_used", "status": "PASS", "participants": []string{"c", "go"}, "values": M{"c": 1, "go": 1}, "call_count": 1},
		{"name": "rsmi_count[0].count", "status": "PASS", "values": M{"c": 2, "go": 2}},
		{"name": "max[0].count", "status": "N/A", "participants": []string{"c"}, "values": M{"c": 4}},
		{"name": "all[37].cus", "status": "PASS", "values": M{"hy": 8, "c": 8, "go": 8}},
		{"name": "all[2].max", "status": "PASS", "participants": []string{"c", "go"}, "values": M{"c": 4, "go": 4}},
		{"name": "vinfo[37].memory_total", "status": "FAIL", "values": M{"hy": 8, "c": 9, "go": 8}, "call_count": 1, "issue_id": "E123"},
	}}
	out := tablesFor(t, v).comparisonTable()
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "计算单元数") && (!strings.Contains(line, "虚拟卡 37") || !strings.Contains(line, "三方一致")) {
			t.Fatalf("later failed sample or composite naming corrupted an earlier comparison: %s", line)
		}
		if strings.Contains(line, "RSMI 设备数量") && (!strings.Contains(line, "不提供") || !strings.Contains(line, "C↔Go 一致")) {
			t.Fatalf("missing RSMI capability should not prevent C/Go comparison: %s", line)
		}
	}
	for _, want := range []string{"已用显存", "RSMI 设备数量", "虚拟卡数量上限", "无对应项", "E123"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q:\n%s", want, out)
		}
	}
}

func TestExecutionTableKeepsAssignedIssueAndCallReferences(t *testing.T) {
	v := &Verifier{args: Args{SelectGo: true}, calls: []M{
		{"layer": "c", "operation": "count", "status": "PASS"},
		{"layer": "go", "operation": "count", "status": "FAIL", "error": "vendor failure", "issue_id": "E042", "call_id": "CALL0002"},
	}}
	out := tablesFor(t, v).executionTable()
	if !strings.Contains(out, "E042") || !strings.Contains(out, "CALL0002") || strings.Contains(out, "dmiGetDeviceCount") {
		t.Fatalf("selected call and assigned references must be preserved:\n%s", out)
	}
}
