/*
 * Licensed to the Apache Software Foundation (ASF) under one or more
 * contributor license agreements.  See the NOTICE file distributed with
 * this work for additional information regarding copyright ownership.
 * The ASF licenses this file to You under the Apache License, Version 2.0
 * (the "License"); you may not use this file except in compliance with
 * the License.  You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

package test

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"

	compSkill "dubbo-admin-ai/component/skill"
	"dubbo-admin-ai/runtime"
)

func TestSkillComponentScansTheSourcesOnce(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	defer slog.SetDefault(previous)

	enterprise := t.TempDir()
	customer := t.TempDir()
	writeSkill(t, enterprise, "shared-name", "Use when the enterprise manual applies.")
	writeSkill(t, customer, "shared-name", "Use when the customer environment applies.")

	spec := compSkill.Spec{EnterprisePaths: []string{enterprise}, CustomerPaths: []string{customer}}
	spec.ApplyDefaults()
	component := compSkill.NewComponent(spec)
	if err := component.Init(runtime.NewRuntime()); err != nil {
		t.Fatalf("Init() error: %v", err)
	}
	if got := strings.Count(logs.String(), "Skill asset overridden"); got != 1 {
		t.Fatalf("the override was logged %d times, want once: %q", got, logs.String())
	}
}
