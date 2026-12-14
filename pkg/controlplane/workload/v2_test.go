/*
 * Licensed to the Apache Software Foundation (ASF) under one or more
 * contributor license agreements. See the NOTICE file distributed with
 * this work for additional information regarding copyright ownership.
 * The ASF licenses this file to You under the Apache License, Version 2.0
 * (the "License"); you may not use this file except in compliance with
 * the License. You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

package workload

import (
	"encoding/hex"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/prototext"
	"google.golang.org/protobuf/proto"

	wire "github.com/apache/dubbo-admin/api/workload/v2"
)

func example(t *testing.T, name string, m proto.Message) {
	t.Helper()
	read := func(suffix string) []byte {
		t.Helper()
		b, err := os.ReadFile("../../../api/workload/v2/testdata/" + name + "." + suffix)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	if err := prototext.Unmarshal(read("textproto"), m); err != nil {
		t.Fatal(err)
	}
	b, err := proto.MarshalOptions{Deterministic: true}.Marshal(m)
	if err != nil || hex.EncodeToString(b) != strings.TrimSpace(string(read("hex"))) {
		t.Fatalf("%s wire example changed: %v", name, err)
	}
}

func TestV2Interoperability(t *testing.T) {
	in := new(wire.SyncRequest)
	example(t, "request", in)
	b, err := json.Marshal(declarationV2(in))
	if err != nil {
		t.Fatal(err)
	}
	d, err := Parse(b)
	if err != nil {
		t.Fatal(err)
	}
	r := d.Reports[0]
	if d.MappingCandidates["demo.Price"][0] != "pricing" || d.Served.Successful != 9007199254740993 ||
		r.MetadataReads.Confirmed != 2 || r.Resources[0].AcceptedAt != 1700000000000 || r.Destinations[0].Logical.Successful != 1 {
		t.Fatalf("lost declaration fields: %+v", d)
	}
	expected := new(wire.SyncResponse)
	example(t, "response", expected)
	got := responseV2(Snapshot{Bindings: []Binding{{Contract: d.References[0], Application: "pricing", Target: r.Target}},
		MetadataProtocol: RevisionProtocol, MetadataRevisions: map[string]RevisionSet{r.Target: {
			Application: "pricing", Generation: strings.Repeat("a", 64), Authority: strings.Repeat("b", 64),
			Members: map[string]string{strings.Repeat("c", 32): strings.Repeat("d", 32)}, Revisions: []string{d.MetadataRevision},
		}}})
	if !proto.Equal(got, expected) {
		t.Fatalf("unexpected response %s", got)
	}
	remote := responseV2(Snapshot{Bindings: []Binding{{Contract: d.References[0], GatewayAddress: "gw:15443", GatewayIdentity: "gateway"}},
		Unresolved: []Issue{{Contract: d.Providers[0], Reason: "ambiguous"}}})
	if remote.Bindings[0].GetGatewayAddress() != "gw:15443" || remote.Bindings[0].GetGatewayIdentity() != "gateway" ||
		remote.Unresolved[0].Reason != "ambiguous" {
		t.Fatalf("incomplete response %s", remote)
	}
}
