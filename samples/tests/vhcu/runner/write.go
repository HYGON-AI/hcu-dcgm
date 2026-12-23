// Copyright (c) 2026 Hygon Information Technology Co., Ltd.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"syscall"
	"time"
)

func exclusiveLock(name string) (func(), error) {
	return lockAt("/tmp", name)
}

func (v *Verifier) acquireLock(name string) (func(), error) {
	if v.lockDir == "" {
		return exclusiveLock(name)
	}
	return lockAt(v.lockDir, name)
}

func lockAt(directory, name string) (func(), error) {
	fd, err := syscall.Open(filepath.Join(directory, "vhcu-verify-"+name+".lock"), syscall.O_CREAT|syscall.O_RDWR|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0600)
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		syscall.Close(fd)
		return nil, fmt.Errorf("another verifier holds %s lock: %w", name, err)
	}
	return func() { syscall.Close(fd) }, nil
}
func (v *Verifier) configToken(id int) (any, error) {
	st, err := os.Stat(filepath.Join(v.configDir, fmt.Sprintf("vdev%d.conf", id)))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	raw, ok := st.Sys().(*syscall.Stat_t)
	if !ok {
		return nil, errors.New("configuration stat token unavailable")
	}
	return []int64{int64(raw.Dev), int64(raw.Ino), st.ModTime().UnixNano()}, nil
}
func (v *Verifier) persist(event M) error {
	if event != nil {
		event["at"] = time.Now().UTC().Format(time.RFC3339Nano)
		v.journal["events"] = append(v.journal["events"].([]M), event)
	}
	v.journal["owned"] = v.owned
	return writeJSON(filepath.Join(v.output, "journal.json"), v.journal)
}
func (v *Verifier) requireSnapshot(tag string) (map[int]M, error) {
	if err := v.ctx.Err(); err != nil {
		return nil, err
	}
	var state map[int]M
	var complete bool
	if v.args.All {
		state, complete = v.snapshot(tag)
	} else {
		state, complete = v.writeSnapshot(tag)
	}
	if err := v.ctx.Err(); err != nil {
		return nil, err
	}
	if !complete {
		return nil, errors.New("write refused: cannot establish complete verification snapshot")
	}
	return state, nil
}
func (v *Verifier) mutate(layer, op string, id, cus, mem int) (M, error) {
	if err := v.ctx.Err(); err != nil {
		return nil, err
	}
	targets := []int{}
	switch op {
	case "update", "destroy", "cycle":
		targets = append(targets, id)
	case "destroy_all":
		targets = sortedIDs(v.owned)
	}
	for _, target := range targets {
		owner := v.owned[target]
		var current M
		if owner != nil {
			layer := "c"
			if !v.args.All {
				layer = "go"
			}
			current = v.call(layer, "vinfo", target, 0, 0)
		}
		token, err := v.configToken(target)
		if err != nil || owner == nil || owner["uncertain"] == true || !ok(current) || !sameIdentity(object(owner["fingerprint"]), object(current["data"])) || !reflect.DeepEqual(token, owner["config_token"]) {
			v.note(fmt.Sprintf("write.ownership[%d]", target), "FAIL", "owned identity/config changed or uncertain; mutation refused")
			return nil, fmt.Errorf("cannot verify ownership of vHCU %d", target)
		}
	}
	// The intent and uncertainty must reach disk before a write is sent.
	if err := v.persist(M{"phase": "intent", "layer": layer, "op": op, "id": id, "cus": cus, "memory_mib": mem}); err != nil {
		return nil, err
	}
	for _, target := range targets {
		v.owned[target]["uncertain"] = true
	}
	if len(targets) > 0 {
		if err := v.persist(nil); err != nil {
			return nil, err
		}
	}
	result := v.call(layer, op, id, cus, mem)
	if err := v.persist(M{"phase": "returned", "layer": layer, "op": op, "id": id, "status": result["status"]}); err != nil {
		return nil, err
	}
	if !ok(result) {
		v.note("write."+layer+"."+op, "FAIL", "operation failed; inspect journal and live state before manual recovery")
		return result, fmt.Errorf("%s %s failed; subsequent mutations stopped", layer, op)
	}
	return result, nil
}
func (v *Verifier) assertBaseline(expected map[int]M, tag string) error {
	actual, err := v.requireSnapshot(tag)
	if err != nil {
		return err
	}
	good := reflect.DeepEqual(sortedIDs(expected), sortedIDs(actual))
	for id, item := range expected {
		good = good && sameIdentity(item, actual[id])
	}
	v.note(tag+".restoration", verdict(good), "ID set and static resources must match baseline")
	if !good {
		return errors.New("state did not return to baseline")
	}
	return nil
}
func (v *Verifier) writeTests() error {
	unlock, err := v.acquireLock(fmt.Sprintf("device-%d", v.args.Device))
	if err != nil {
		return err
	}
	defer unlock()
	// Cleanup remains inside the card lock, and runs only after writers are reaped.
	defer func() { old := v.ctx; v.ctx = context.Background(); defer func() { v.ctx = old }(); v.cleanup() }()
	physical := v.args.Device
	baseline, err := v.requireSnapshot("write.baseline")
	if err != nil {
		return err
	}
	v.journal["baseline"] = baseline
	if err = v.persist(M{"phase": "baseline", "physical_id": physical}); err != nil {
		return err
	}
	if len(onPhysical(baseline, physical)) != 0 {
		return errors.New("write refused: selected card already has vHCUs")
	}
	busyLayers := []string{"go"}
	resourceLayer := "go"
	if v.args.All {
		busyLayers = []string{"c", "go"}
		resourceLayer = "c"
	}
	for _, layer := range busyLayers {
		r := v.call(layer, "pbusy", physical, 0, 0)
		if !ok(r) || !equal(data(r, "busy"), 0) {
			return errors.New("write refused: card busy or busy state unknown")
		}
	}
	remaining := v.call(resourceLayer, "remaining", physical, 0, 0)
	maxCU, maxMem := v.args.CUs, v.args.Memory
	if v.args.UpdateCUs > maxCU {
		maxCU = v.args.UpdateCUs
	}
	if v.args.UpdateMemory > maxMem {
		maxMem = v.args.UpdateMemory
	}
	if !ok(remaining) || integer(data(remaining, "remaining_cus")) < maxCU || integer(data(remaining, "remaining_memory")) < maxMem*1048576 {
		return errors.New("write refused: insufficient or unknown resources")
	}
	if (v.args.UpdateCUs == -1 || v.args.UpdateCUs == v.args.CUs) && (v.args.UpdateMemory == -1 || v.args.UpdateMemory == v.args.Memory) {
		return errors.New("update test must change at least one resource")
	}
	writeLayers := []string{"hy", "go"}
	destructions := []string{"destroy"}
	if v.args.All {
		destructions = []string{"destroy", "destroy_all"}
	}
	for _, layer := range writeLayers {
		for _, destruction := range destructions {
			tag := "write." + layer + "." + destruction
			before, err := v.requireSnapshot(tag + ".before")
			if err != nil {
				return err
			}
			created, err := v.mutate(layer, "create", physical, v.args.CUs, v.args.Memory)
			if err != nil {
				return err
			}
			after, err := v.requireSnapshot(tag + ".created")
			if err != nil {
				return err
			}
			id, err := claimCreated(before, after, physical, v.args.CUs, v.args.Memory)
			if err != nil {
				return err
			}
			token, err := v.configToken(id)
			if err != nil {
				return err
			}
			v.owned[id] = M{"fingerprint": after[id], "config_token": token, "uncertain": false}
			if err = v.persist(M{"phase": "ownership-confirmed", "id": id}); err != nil {
				return err
			}
			if layer == "go" {
				good := reflect.DeepEqual(ints(data(created, "ids")), []int{id})
				v.note("write.go.create.returned-ids", verdict(good), "returned IDs must equal observed new IDs")
				if !good {
					return errors.New("Go creation returned IDs disagree with new devices")
				}
			}
			if _, err = v.mutate(layer, "update", id, v.args.UpdateCUs, v.args.UpdateMemory); err != nil {
				return err
			}
			updated, err := v.requireSnapshot(tag + ".updated")
			if err != nil {
				return err
			}
			actual := updated[id]
			if actual == nil || !equal(actual["physical_id"], physical) {
				return errors.New("updated identity uncertain; manual recovery required")
			}
			token, err = v.configToken(id)
			if err != nil {
				return err
			}
			v.owned[id] = M{"fingerprint": actual, "config_token": token, "uncertain": false}
			if err = v.persist(nil); err != nil {
				return err
			}
			targetCU, expectedMem := v.args.UpdateCUs, v.args.UpdateMemory
			if targetCU == -1 {
				targetCU = v.args.CUs
			}
			if expectedMem == -1 {
				expectedMem = v.args.Memory
			}
			good := equal(actual["cus"], targetCU) && equal(actual["memory_total"], int64(expectedMem)*1048576)
			v.note("write."+layer+".update.target", verdict(good), "requested values must be reached; -1 fields must remain unchanged")
			if !good {
				return errors.New("update did not reach expected resources")
			}
			if v.args.All && destruction == "destroy" {
				if layer == "hy" {
					v.call("hy", "cycle", id, 0, 0)
				} else {
					if _, err = v.mutate(layer, "cycle", id, 0, 0); err != nil {
						return err
					}
					v.owned[id]["uncertain"] = false
					if err = v.persist(nil); err != nil {
						return err
					}
				}
			}
			if destruction == "destroy_all" {
				current, err := v.requireSnapshot(tag + ".batch-preflight")
				if err != nil {
					return err
				}
				for _, vid := range onPhysical(current, physical) {
					owner := v.owned[vid]
					if owner == nil || owner["uncertain"] == true {
						return errors.New("batch destroy refused: card contains unowned or uncertain vHCU")
					}
				}
				if !reflect.DeepEqual(onPhysical(current, physical), sortedIDs(v.owned)) {
					return errors.New("batch destroy refused: owned ID set differs from target card")
				}
			}
			target := id
			if destruction == "destroy_all" {
				target = physical
			}
			if _, err = v.mutate(layer, destruction, target, 0, 0); err != nil {
				return err
			}
			if err = v.assertBaseline(before, tag+".restored"); err != nil {
				return err
			}
			delete(v.owned, id)
			if err = v.persist(M{"phase": "ownership-released", "id": id}); err != nil {
				return err
			}
		}
	}
	if err = v.assertBaseline(baseline, "write.final"); err != nil {
		return err
	}
	if v.args.Encryption {
		return v.encryptionTests()
	}
	v.note("global encryption mutation", "SKIP", "requires --encryption-test")
	return nil
}
func (v *Verifier) cleanup() {
	for _, id := range sortedIDs(v.owned) {
		owner := v.owned[id]
		name := fmt.Sprintf("cleanup[%d]", id)
		if owner["uncertain"] == true {
			v.note(name, "FAIL", "outcome/identity uncertain; automatic deletion refused, inspect journal")
			continue
		}
		layer := "go"
		current := v.call(layer, "vinfo", id, 0, 0)
		token, err := v.configToken(id)
		if err != nil || !ok(current) || !sameIdentity(object(owner["fingerprint"]), object(current["data"])) || !reflect.DeepEqual(token, owner["config_token"]) {
			v.note(name, "FAIL", "identity/config changed; automatic deletion refused")
			continue
		}
		if _, err = v.mutate(layer, "destroy", id, 0, 0); err != nil {
			v.note(name, "FAIL", err.Error())
			continue
		}
		state, err := v.requireSnapshot("cleanup")
		complete := err == nil
		if !complete || state[id] != nil {
			v.note(name, "FAIL", "cannot confirm deletion; manual inspection required")
			continue
		}
		delete(v.owned, id)
		v.note(name, "PASS", "removed only device registered to this run")
		if err = v.persist(M{"phase": "cleanup-complete", "id": id}); err != nil {
			v.note(name, "FAIL", err.Error())
		}
	}
	if len(v.owned) > 0 {
		if err := v.persist(M{"phase": "manual-recovery-required", "ids": sortedIDs(v.owned)}); err != nil {
			v.note("cleanup.journal", "FAIL", err.Error())
		}
	}
}
func (v *Verifier) encryptionTests() (err error) {
	unlock, err := v.acquireLock("GLOBAL-encryption")
	if err != nil {
		return err
	}
	defer unlock()
	initial := v.triplet("encryption", 0, []string{"enabled"}, nil)
	original, isBool := data(initial["c"], "enabled").(bool)
	if !allOK(initial) || !isBool || !equal(data(initial["hy"], "enabled"), original) || !equal(data(initial["go"], "enabled"), original) {
		return errors.New("cannot establish original global encryption state")
	}
	v.journal["encryption_original"] = original
	if err = v.persist(M{"phase": "encryption-baseline", "enabled": original}); err != nil {
		return err
	}
	restore := 0
	if original {
		restore = 1
	}
	opposite := 1 - restore
	defer func() {
		old := v.ctx
		v.ctx = context.Background()
		defer func() { v.ctx = old }()
		_, restoreErr := v.mutate("c", "encrypt", restore, 0, 0)
		final := v.triplet("encryption", 0, []string{"enabled"}, nil)
		good := restoreErr == nil && allOK(final)
		for _, r := range final {
			good = good && equal(data(r, "enabled"), original)
		}
		phase := "encryption-restore-failed"
		if good {
			phase = "encryption-restored"
		}
		v.note("encryption.restore", verdict(good), "restore and verify original GLOBAL encryption state")
		persistErr := v.persist(M{"phase": phase, "enabled": original})
		if !good && err == nil {
			err = errors.New("global encryption restoration unconfirmed")
		}
		if persistErr != nil {
			err = persistErr
		}
	}()
	for _, layer := range layers {
		if _, err = v.mutate(layer, "encrypt", opposite, 0, 0); err != nil {
			return err
		}
		actual := v.triplet("encryption", 0, []string{"enabled"}, nil)
		good := allOK(actual)
		for _, r := range actual {
			good = good && equal(data(r, "enabled"), !original)
		}
		v.note("encryption."+layer+".target", verdict(good), "must actually toggle away from original global state")
		if !good {
			return errors.New("encryption did not reach requested state")
		}
		if _, err = v.mutate(layer, "encrypt", restore, 0, 0); err != nil {
			return err
		}
		restored := v.triplet("encryption", 0, []string{"enabled"}, nil)
		if !allOK(restored) {
			return errors.New("encryption restoration failed")
		}
		for _, r := range restored {
			if !equal(data(r, "enabled"), original) {
				return errors.New("encryption restoration failed")
			}
		}
	}
	return nil
}
