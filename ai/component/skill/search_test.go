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
	"strings"
	"testing"
)

func TestSearchMatchesASymptom(t *testing.T) {
	root := t.TempDir()
	writeSkillDir(t, root, "dns-failure", "Use when CoreDNS resolution fails and the pod cannot reach a sibling service.", "body")
	writeSkillDir(t, root, "disk-pressure", "Use when a PVC stays pending because the node is under disk pressure.", "body")

	catalog := mustCatalog(t, NewDirSource(root, SourceCustomer, 0))
	candidates := catalog.Search("CoreDNS 解析失败", 5)
	if len(candidates) == 0 {
		t.Fatal("the symptom did not match any skill")
	}
	if candidates[0].Name != "dns-failure" {
		t.Fatalf("the first candidate is %q, want %q", candidates[0].Name, "dns-failure")
	}
}

func TestSearchPrefersTheNamedSkill(t *testing.T) {
	root := t.TempDir()
	writeSkillDir(t, root, "network-policy", "Use when a connection times out between two namespaces.", "body")
	writeSkillDir(t, root, "storage-mount", "Use when a volume cannot be mounted by the pod.", "body")

	catalog := mustCatalog(t, NewDirSource(root, SourceCustomer, 0))
	candidates := catalog.Search("network-policy", 5)
	if len(candidates) == 0 {
		t.Fatal("the named skill was not found")
	}
	if candidates[0].Name != "network-policy" {
		t.Fatalf("the first candidate is %q, want %q", candidates[0].Name, "network-policy")
	}
}

func TestSearchIgnoresAnUnrelatedQuestion(t *testing.T) {
	root := t.TempDir()
	writeSkillDir(t, root, "dns-failure", "Use when CoreDNS resolution fails.", "body")

	catalog := mustCatalog(t, NewDirSource(root, SourceCustomer, 0))
	candidates := catalog.Search("how do I configure the dubbo admin console port", 5)
	for _, candidate := range candidates {
		if candidate.Name == "dns-failure" {
			t.Fatalf("an unrelated question matched %q", candidate.Name)
		}
	}
}

func TestSearchTruncatesToTopK(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"one", "two", "three", "four"} {
		writeSkillDir(t, root, name, "Use when the shared symptom applies to the "+name+" case.", "body")
	}
	catalog := mustCatalog(t, NewDirSource(root, SourceCustomer, 0))
	candidates := catalog.Search("shared symptom", 2)
	if len(candidates) != 2 {
		t.Fatalf("Search() returned %d candidates, want 2", len(candidates))
	}
}

func TestSearchWithAnEmptyQuery(t *testing.T) {
	root := t.TempDir()
	writeSkillDir(t, root, "dns-failure", "Use when CoreDNS resolution fails.", "body")
	catalog := mustCatalog(t, NewDirSource(root, SourceCustomer, 0))
	if candidates := catalog.Search("   ", 5); len(candidates) != 0 {
		t.Fatalf("Search() returned %+v, want no candidates", candidates)
	}
}

func TestSearchOnAnEmptyCatalog(t *testing.T) {
	catalog := mustCatalog(t, NewDirSource(t.TempDir(), SourceCustomer, 0))
	if candidates := catalog.Search("anything", 5); len(candidates) != 0 {
		t.Fatalf("Search() returned %+v, want no candidates", candidates)
	}
}

func TestTokenizeSplitsLatinAndCJK(t *testing.T) {
	tokens := tokenize("CoreDNS 解析失败 504")
	joined := strings.Join(tokens, "|")
	for _, want := range []string{"coredns", "解析", "504"} {
		if !strings.Contains(joined, want) {
			t.Errorf("tokenize() = %q, want it to contain %q", joined, want)
		}
	}
}
