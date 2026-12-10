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
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"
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
	spec := Spec{UserPaths: []string{"relative/path"}}
	err := spec.Validate()
	if err == nil {
		t.Fatal("Validate() accepted a relative user path")
	}
}
