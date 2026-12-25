// Copyright (c) 2026 Hygon Information Technology Co., Ltd.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

func fileFingerprint(path string) M {
	out := M{"path": path, "available": false}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		out["error"] = err.Error()
		return out
	}
	out["realpath"] = resolved
	f, err := os.Open(resolved)
	if err != nil {
		out["error"] = err.Error()
		return out
	}
	defer f.Close()
	hash := sha256.New()
	size, err := io.Copy(hash, f)
	if err != nil {
		out["error"] = err.Error()
		return out
	}
	out["available"], out["size"], out["sha256"] = true, size, fmt.Sprintf("%x", hash.Sum(nil))
	return out
}

func (v *Verifier) collectEnvironment() {
	v.meta["arguments"] = v.args
	commands := map[string][]string{
		"kernel": {"uname", "-srmo"}, "go_version": {v.args.Go, "version"}, "cc_version": {v.args.CC, "--version"},
		"source_revision": {"git", "rev-parse", "HEAD"},
		"source_changes":  {"git", "status", "--porcelain", "--untracked-files=no", "--", "pkg/dcgm", "go.mod", "go.sum", "samples/tests/vhcu"},
	}
	environment := M{}
	// Keep a deterministic order and retain optional collection failures as metadata.
	for _, name := range []string{"kernel", "go_version", "cc_version", "source_revision", "source_changes"} {
		if name == "cc_version" && !v.layerEnabled("c") && !v.layerEnabled("go") {
			continue
		}
		environment[name] = runProcess(v.ctx, commands[name], v.raw, "env-"+name, 10, nil, v.root)
	}
	files := M{}
	for _, pattern := range []string{"/etc/os-release", "/sys/module/h*cu/version", "/sys/module/h*cu/srcversion", "/opt/dtk/.info/version-dev"} {
		paths := []string{pattern}
		if strings.ContainsAny(pattern, "*?[") {
			matches, err := filepath.Glob(pattern)
			if err != nil {
				files[pattern] = M{"available": false, "error": err.Error()}
				continue
			}
			paths = matches
			if len(paths) == 0 {
				files[pattern] = M{"available": false, "error": "no matching path"}
				continue
			}
		}
		for _, path := range paths {
			b, err := os.ReadFile(path)
			if err != nil {
				files[path] = M{"available": false, "error": err.Error()}
			} else {
				files[path] = M{"available": true, "value": strings.TrimSpace(string(b))}
			}
		}
	}
	environment["files"] = files
	v.meta["environment"] = environment
	v.meta["selected_layers"] = v.args.selectedLayers()
	sources := M{}
	for _, path := range []string{"go.mod", "go.sum", "pkg/dcgm/api.go", "pkg/dcgm/device_info.go", "pkg/dcgm/include/dmi_error.h", "pkg/dcgm/include/dmi_virtual.h", "pkg/dcgm/include/rocm_smi.h", "samples/tests/vhcu/c_probe.c", "samples/tests/vhcu/go_probe/main.go"} {
		sources[path] = fileFingerprint(filepath.Join(v.root, path))
	}
	v.meta["source_files"] = sources
	toolSources, _ := filepath.Glob(filepath.Join(v.here, "runner", "*.go"))
	toolSources = append(toolSources, filepath.Join(v.here, "verify.sh"))
	for _, path := range toolSources {
		relative, err := filepath.Rel(v.root, path)
		if err == nil {
			sources[relative] = fileFingerprint(path)
		}
	}
}

func runtimeLibraries(dependencies M) M {
	out := M{}
	for _, line := range strings.Split(text(dependencies["stdout"]), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 || fields[1] != "=>" || !filepath.IsAbs(fields[2]) {
			continue
		}
		if strings.HasPrefix(fields[0], "libhydmi") || strings.HasPrefix(fields[0], "librocm_smi64") {
			out[fields[0]] = fileFingerprint(fields[2])
		}
	}
	return out
}
