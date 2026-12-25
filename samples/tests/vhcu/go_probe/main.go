// Copyright (c) 2026 Hygon Information Technology Co., Ltd.
// SPDX-License-Identifier: Apache-2.0
// Calls the current exported api.go functions; stdout logs use a framed result.
package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strconv"

	"github.com/HYGON-AI/hcu-dcgm/v3/pkg/dcgm"
)

func emit(data any, err error) {
	r := map[string]any{"ok": err == nil, "data": data}
	if err != nil {
		r["error"] = err.Error()
	}
	b, marshalErr := json.Marshal(r)
	if marshalErr != nil {
		fmt.Fprintln(os.Stderr, marshalErr)
		os.Exit(2)
	}
	fmt.Printf("VHCU_JSON:%s\n", b)
}

func virtual(v dcgm.VDeviceInfo, id int) map[string]any {
	return map[string]any{"id": id, "reported_id": v.VdvInd, "physical_id": v.DvInd,
		"cus": v.VComputeUnitCount, "memory_total": uint64(v.VMemoryTotal),
		"memory_used": uint64(v.VMemoryUsed), "container_id": v.ContainerID,
		"busy": v.VPercent, "name": v.Name, "bdf": v.PciBusNumber}
}

func execute(op string, id, cus, mem int) (data any, err error) {
	defer func() {
		if r := recover(); r != nil {
			data, err = nil, fmt.Errorf("panic: %v", r)
		}
	}()
	data = map[string]any{}
	switch op {
	case "count":
		var n int
		n, err = dcgm.DeviceCount()
		data = map[string]any{"count": n}
	case "rsmi_count":
		var n int
		n, err = dcgm.NumMonitorDevices()
		data = map[string]any{"count": n}
	case "vcount":
		var n int
		n, err = dcgm.VDeviceCount()
		data = map[string]any{"count": n}
	case "pinfo":
		var v dcgm.DMIDeviceInfo
		v, err = dcgm.GetDeviceInfo(id)
		data = map[string]any{"id": id, "physical_id": v.DeviceID, "cus": v.ComputeUnitCount, "memory_total": uint64(v.GlobalMemSize), "memory_used": uint64(v.UsageMemSize), "name": v.Name}
	case "vinfo":
		var v dcgm.VDeviceInfo
		v, err = dcgm.VDeviceSingleInfo(id)
		data = virtual(v, id)
	case "vlist":
		var devices []dcgm.VDeviceInfo
		devices, err = dcgm.VDeviceInfos()
		list := make([]map[string]any, 0, len(devices))
		for _, v := range devices {
			list = append(list, virtual(v, v.VdvInd))
		}
		data = list
	case "vbyphysical":
		var n int
		var ids []int
		n, ids, err = dcgm.VDeviceByDvInd(id)
		if ids == nil {
			ids = []int{}
		}
		data = map[string]any{"count": n, "ids": ids}
	case "remaining":
		var cu, memory uint64
		cu, memory, err = dcgm.DeviceRemainingInfo(id)
		data = map[string]any{"remaining_cus": cu, "remaining_memory": memory}
	case "pbusy", "vbusy":
		var busy int
		if op == "pbusy" {
			busy, err = dcgm.HCUUse(id)
		} else {
			busy, err = dcgm.VDevBusyPercent(id)
		}
		data = map[string]any{"busy": busy}
	case "bdf":
		var bdf string
		bdf, err = dcgm.PicBusInfo(id)
		data = map[string]any{"bdf": bdf}
	case "encryption":
		var enabled bool
		enabled, err = dcgm.EncryptionVMStatus()
		data = map[string]any{"enabled": enabled}
	case "encrypt":
		err = dcgm.SetEncryptionVMStatus(id != 0)
	case "create":
		var ids []int
		ids, err = dcgm.CreateVDevices(id, 1, []int{cus}, []int{mem})
		data = map[string]any{"ids": ids}
	case "update":
		err = dcgm.UpdateSingleVDevice(id, cus, mem)
	case "destroy":
		err = dcgm.DestroySingleVDevice(id)
	case "destroy_all":
		err = dcgm.DestroyVDevice(id)
	case "cycle":
		err = dcgm.StartVDevice(id)
		if err == nil {
			err = dcgm.StopVDevice(id)
		}
	case "physical", "all":
		var devices []dcgm.PhysicalDeviceInfo
		if op == "physical" {
			var device dcgm.PhysicalDeviceInfo
			device, err = dcgm.GetDeviceByDvInd(id)
			devices = []dcgm.PhysicalDeviceInfo{device}
		} else {
			devices, err = dcgm.AllDeviceInfos()
		}
		list := make([]map[string]any, 0, len(devices))
		for _, p := range devices {
			ids := []int{}
			virtuals := []map[string]any{}
			for _, v := range p.VirtualDevices {
				ids = append(ids, v.VdvInd)
				virtuals = append(virtuals, virtual(v, v.VdvInd))
			}
			list = append(list, map[string]any{"id": p.Device.DvInd, "ids": ids, "count": p.Device.VDeviceCount, "max": p.Device.MaxVDeviceCount, "bdf": p.Device.PciBusNumber, "vdevices": virtuals})
		}
		data = list
	case "deviceinfos":
		var devices []dcgm.DeviceInfo
		devices, err = dcgm.DeviceInfos()
		list := make([]map[string]any, 0, len(devices))
		for _, p := range devices {
			list = append(list, map[string]any{"id": p.DvInd, "count": p.VDeviceCount})
		}
		data = list
	default:
		err = fmt.Errorf("unknown operation: %s", op)
	}
	return
}

func parseArg(args []string, index int) (int, error) {
	if index >= len(args) {
		return 0, nil
	}
	n, err := strconv.Atoi(args[index])
	if err != nil {
		return 0, fmt.Errorf("argument %d (%q) must be an integer: %w", index, args[index], err)
	}
	return n, nil
}

func main() {
	_ = flag.Set("logtostderr", "true")
	flag.Parse()
	if len(os.Args) < 2 {
		os.Exit(2)
	}
	if err := dcgm.Init(); err != nil {
		emit(nil, fmt.Errorf("dcgm.Init: %w", err))
		os.Exit(1)
	}
	if os.Args[1] == "serve" {
		// Keep initialization and every API call in this same process.
		emit(map[string]any{"initialized": true}, nil)
		scanner := bufio.NewScanner(os.Stdin)
		for scanner.Scan() {
			var r struct {
				Op  string `json:"op"`
				ID  int    `json:"id"`
				CU  int    `json:"cus"`
				Mem int    `json:"mem"`
			}
			if err := json.Unmarshal(scanner.Bytes(), &r); err != nil {
				emit(nil, err)
				continue
			}
			data, err := execute(r.Op, r.ID, r.CU, r.Mem)
			emit(data, err)
		}
		err := scanner.Err()
		if shutdown := dcgm.ShutDown(); shutdown != nil && err == nil {
			err = shutdown
		}
		emit(map[string]any{"shutdown": true}, err)
		return
	}
	args := [3]int{}
	var err error
	for i := range args {
		args[i], err = parseArg(os.Args, i+2)
		if err != nil {
			if shutdown := dcgm.ShutDown(); shutdown != nil {
				err = fmt.Errorf("%w; dcgm.ShutDown: %v", err, shutdown)
			}
			emit(nil, err)
			os.Exit(1)
		}
	}
	data, err := execute(os.Args[1], args[0], args[1], args[2])
	if shutdown := dcgm.ShutDown(); shutdown != nil && err == nil {
		err = shutdown
	}
	emit(data, err)
	if err != nil {
		os.Exit(1)
	}
}
