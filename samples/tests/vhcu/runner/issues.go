// Copyright (c) 2026 Hygon Information Technology Co., Ltd.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"strings"
)

// References group identical errors, while every original call stays in the report.
func (v *Verifier) assignIssues() {
	ids := map[string]string{}
	for _, r := range v.calls {
		if r["status"] != "FAIL" {
			continue
		}
		op := text(r["operation"])
		reason := strings.TrimSpace(text(r["error"]))
		api, _ := apiNames(op)
		if api != "" {
			reason = strings.TrimPrefix(reason, "Error "+api+": ")
		}
		key := fmt.Sprintf("%s:%v:%s", op, r["id"], reason)
		if reason == "" {
			key += ":" + text(r["layer"])
		}
		id, found := ids[key]
		if !found {
			id = fmt.Sprintf("E%03d", len(ids)+1)
			ids[key] = id
		}
		r["issue_id"] = id
	}
	for _, r := range v.checks {
		if r["status"] != "FAIL" {
			continue
		}
		key := "check:" + text(r["name"]) + ":" + text(r["reason"])
		id, found := ids[key]
		if !found {
			id = fmt.Sprintf("E%03d", len(ids)+1)
			ids[key] = id
		}
		r["issue_id"] = id
	}
}
