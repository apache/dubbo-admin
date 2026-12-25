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

package skill

import (
	"net"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	airuntime "dubbo-admin-ai/runtime"
)

func TestUserPathsFromEnvironmentOverrideConfig(t *testing.T) {
	first := t.TempDir()
	second := t.TempDir()
	t.Setenv(SkillsDirsEnv, first+string(os.PathListSeparator)+second)

	spec := Spec{UserPaths: []string{"/configured/skills"}}
	got := spec.userPaths()
	want := []string{first, second}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("userPaths() = %v, want %v", got, want)
	}
}

func TestUserPathsFromEnvironmentDropBlankEntries(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(SkillsDirsEnv, string(os.PathListSeparator)+dir+string(os.PathListSeparator))

	spec := Spec{}
	if got := spec.userPaths(); !reflect.DeepEqual(got, []string{dir}) {
		t.Fatalf("userPaths() = %v, want only %q", got, dir)
	}
}

func TestUserPathsFromConfigWhenTheEnvironmentIsUnset(t *testing.T) {
	t.Setenv(SkillsDirsEnv, "")

	spec := Spec{UserPaths: []string{"/first", "/second"}}
	if got := spec.userPaths(); !reflect.DeepEqual(got, spec.UserPaths) {
		t.Fatalf("userPaths() = %v, want %v", got, spec.UserPaths)
	}
}

func TestUserPathsDefaultToTheHomeDirectory(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("os.UserHomeDir does not read HOME on Windows")
	}
	t.Setenv(SkillsDirsEnv, "")
	home := t.TempDir()
	t.Setenv("HOME", home)

	spec := Spec{}
	want := []string{filepath.Join(home, DefaultUserSkillsDir)}
	if got := spec.userPaths(); !reflect.DeepEqual(got, want) {
		t.Fatalf("userPaths() = %v, want %v", got, want)
	}
}

func TestSpecSourcesPutUserSkillsBetweenCustomerAndBuiltin(t *testing.T) {
	t.Setenv(SkillsDirsEnv, "")

	spec := Spec{
		EnterprisePaths: []string{"/enterprise"},
		CustomerPaths:   []string{"/customer"},
		UserPaths:       []string{"/user"},
	}
	sources := spec.sources()
	names := make([]string, 0, len(sources))
	for _, source := range sources {
		names = append(names, source.Name())
	}
	want := []string{SourceEnterprise, SourceCustomer, SourceUser, SourceBuiltin}
	if !reflect.DeepEqual(names, want) {
		t.Fatalf("sources() = %v, want %v", names, want)
	}
}

func TestSpecValidateRejectsARelativeUserPath(t *testing.T) {
	t.Setenv(SkillsDirsEnv, "")
	spec := Spec{UserPaths: []string{"relative/path"}}
	err := spec.Validate()
	if err == nil {
		t.Fatal("Validate() accepted a relative user path")
	}
}

func TestSpecValidateRejectsARelativeEnvUserPath(t *testing.T) {
	t.Setenv(SkillsDirsEnv, "relative/path")
	spec := Spec{}
	err := spec.Validate()
	if err == nil || !strings.Contains(err.Error(), SkillsDirsEnv) || !strings.Contains(err.Error(), "must be absolute") {
		t.Fatalf("Validate() error = %v, want a relative path rejected for %s", err, SkillsDirsEnv)
	}
}

func TestSpecValidateRejectsARelativeEnvPathAmongAbsoluteOnes(t *testing.T) {
	t.Setenv(SkillsDirsEnv, t.TempDir()+string(os.PathListSeparator)+"relative/path")
	spec := Spec{}
	err := spec.Validate()
	if err == nil || !strings.Contains(err.Error(), SkillsDirsEnv) || !strings.Contains(err.Error(), "must be absolute") {
		t.Fatalf("Validate() error = %v, want the relative entry rejected for %s", err, SkillsDirsEnv)
	}
}

func TestSpecValidateAcceptsAbsoluteEnvUserPathsAndIgnoresBlankEntries(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(SkillsDirsEnv, string(os.PathListSeparator)+dir+string(os.PathListSeparator))
	spec := Spec{}
	if err := spec.Validate(); err != nil {
		t.Fatalf("Validate() error = %v, want absolute environment paths accepted", err)
	}
}

func TestComponentInitRejectsARelativeEnvUserPath(t *testing.T) {
	t.Setenv(SkillsDirsEnv, "relative/path")
	spec := Spec{}
	spec.ApplyDefaults()
	component := NewComponent(spec)
	err := component.Init(airuntime.NewRuntime())
	if err == nil || !strings.Contains(err.Error(), "must be absolute") {
		t.Fatalf("Init() error = %v, want a relative environment path rejected", err)
	}
}

func TestSpecValidateRejectsAMalformedPrivateCIDR(t *testing.T) {
	spec := Spec{AllowedPrivateCIDRs: []string{"10.96.0.0/33"}}
	err := spec.Validate()
	if err == nil || !strings.Contains(err.Error(), "not a CIDR") {
		t.Fatalf("Validate() error = %v, want a CIDR error", err)
	}
}

func TestSpecValidateRejectsABlankValidationAllowlistEntry(t *testing.T) {
	spec := Spec{ValidationAllowlist: []string{"  "}}
	err := spec.Validate()
	if err == nil || !strings.Contains(err.Error(), "validation_allowlist") {
		t.Fatalf("Validate() error = %v, want a validation_allowlist error", err)
	}
}

func TestSpecContentPolicyParsesTheAllowlist(t *testing.T) {
	spec := Spec{AllowedPrivateCIDRs: []string{"10.96.0.0/12", "not-a-cidr"}}
	policy := spec.contentPolicy()
	if len(policy.AllowedPrivateCIDRs) != 1 {
		t.Fatalf("contentPolicy() = %+v, want only the valid network", policy)
	}
	ip := net.ParseIP("10.96.0.10")
	if ip == nil || !policy.AllowedPrivateCIDRs[0].Contains(ip) {
		t.Fatalf("contentPolicy() = %+v, want 10.96.0.10 allowed", policy)
	}
}
