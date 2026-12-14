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

// Package workload contains the contract shared by the in-Pod agent and controller.
// Only the agent has access to a short-lived Pod-bound token.
package workload

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"strings"

	"k8s.io/apimachinery/pkg/util/validation"
)

const (
	Audience         = "dubbo.apache.org/workload"
	Managed          = "dubbo.apache.org/managed"
	Service          = "dubbo.apache.org/service"
	Application      = "dubbo.apache.org/application"
	RevisionProtocol = "revision-v1"
	Source           = "dubbo.apache.org/source"
	AgentName        = "dubbo-agent"
	Socket           = "/var/run/dubbo/agent.sock"
	SyncPath         = "/v1/workloads/sync"
	MaxBytes         = 512 * 1024
)

type Contract struct {
	Interface string `json:"interface"`
	Group     string `json:"group"`
	Version   string `json:"version"`
	Protocol  string `json:"protocol"`
}

type ResourceReport struct {
	Kind       string `json:"kind"`
	Name       string `json:"name"`
	Status     string `json:"status"`
	Version    string `json:"version"`
	AcceptedAt int64  `json:"acceptedAt"`
}
type Calls struct {
	Successful    int64 `json:"successful"`
	Errors        int64 `json:"errors"`
	ElapsedMicros int64 `json:"elapsedMicros"`
}

func (c Calls) valid() bool { return c.Successful >= 0 && c.Errors >= 0 && c.ElapsedMicros >= 0 }

type DestinationReport struct {
	LastHit       string `json:"lastHit,omitempty"`
	Logical       Calls  `json:"logical"`
	ElapsedMicros int64  `json:"elapsedMicros"`
	Cluster       string `json:"cluster"`
	Weight        int64  `json:"weight"`
	MaxRequests   int64  `json:"maxRequests"`
	Successful    int64  `json:"successful"`
	Errors        int64  `json:"errors"`
}
type MetadataReads struct {
	Confirmed int64 `json:"confirmed"`
	Center    int64 `json:"center"`
	Direct    int64 `json:"direct"`
}
type Report struct {
	MetadataReads *MetadataReads      `json:"metadataReads,omitempty"`
	Route         string              `json:"route,omitempty"`
	Target        string              `json:"target"`
	Connection    string              `json:"connection"`
	Available     int                 `json:"available"`
	Ready         bool                `json:"ready"`
	TimeoutMillis int64               `json:"timeoutMillis"`
	Resources     []ResourceReport    `json:"resources"`
	Destinations  []DestinationReport `json:"destinations"`
}
type Declaration struct {
	MappingCandidates map[string][]string `json:"mappingCandidates,omitempty"`
	MetadataRevision  string              `json:"metadataRevision,omitempty"`
	Incarnation       string              `json:"incarnation,omitempty"`
	SDKVersion        string              `json:"sdkVersion,omitempty"`
	Capabilities      string              `json:"capabilities,omitempty"`
	Served            *Calls              `json:"served,omitempty"`
	Reports           []Report            `json:"reports,omitempty"`
	Application       string              `json:"application"`
	Port              int32               `json:"port"`
	Started           bool                `json:"started"`
	Ready             bool                `json:"ready"`
	Stopping          bool                `json:"stopping"`
	Providers         []Contract          `json:"providers"`
	References        []Contract          `json:"references"`
}

type Binding struct {
	Contract        Contract `json:"contract"`
	Target          string   `json:"target"`
	Application     string   `json:"application"`
	GatewayAddress  string   `json:"gatewayAddress,omitempty"`
	GatewayIdentity string   `json:"gatewayIdentity,omitempty"`
}

// RevisionSet describes an authorized target, never a list of dial addresses.
type RevisionSet struct {
	Authority   string            `json:"authority,omitempty"`
	Members     map[string]string `json:"members,omitempty"`
	Application string            `json:"application"`
	Generation  string            `json:"generation"`
	Revisions   []string          `json:"revisions"`
}

type Snapshot struct {
	MetadataProtocol  string                 `json:"metadataProtocol,omitempty"`
	MetadataRevisions map[string]RevisionSet `json:"metadataRevisions,omitempty"`
	Bindings          []Binding              `json:"bindings"`
	Unresolved        []Issue                `json:"unresolved,omitempty"`
}

type Issue struct {
	Contract Contract `json:"contract"`
	Reason   string   `json:"reason"`
}

const instancePattern = "[0-9a-f]{8}-([0-9a-f]{4}-){3}[0-9a-f]{12}"

var validRevision = regexp.MustCompile("^[0-9a-f]{32}$")
var validInstance = regexp.MustCompile("^" + instancePattern + "$")
var validReceipt = regexp.MustCompile("^" + instancePattern + ":[1-9][0-9]{0,18}$")

func Decode(r io.Reader, obj any) error {
	decoder := json.NewDecoder(r)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(obj); err != nil {
		return err
	}
	if decoder.Decode(new(any)) != io.EOF {
		return fmt.Errorf("expected exactly one document")
	}
	return nil
}

func Parse(data []byte) (Declaration, error) {
	var d Declaration
	if len(data) > MaxBytes {
		return d, fmt.Errorf("declaration too large")
	}
	if err := Decode(bytes.NewReader(data), &d); err != nil {
		return d, err
	}
	if len(d.SDKVersion) > 96 || len(d.Capabilities) > 64 || strings.ContainsAny(d.SDKVersion+d.Capabilities, "\x00\r\n") || len(validation.IsDNS1123Subdomain(d.Application)) != 0 || d.Port < 1 || d.Port > 65535 ||
		d.Ready && (!d.Started || len(d.Providers) == 0) || d.Stopping && (d.Ready || d.Started) {
		return d, fmt.Errorf("invalid application, port or readiness")
	}
	for _, contracts := range [][]Contract{d.Providers, d.References} {
		if len(contracts) > 1024 {
			return d, fmt.Errorf("too many contracts")
		}
		seen := map[Contract]bool{}
		for _, c := range contracts {
			if c.Protocol != "tri" || c.Interface == "" || len(c.Interface) > 512 || len(c.Group) > 256 || len(c.Version) > 128 ||
				strings.ContainsAny(c.Interface+c.Group+c.Version, "\x00\n\r") || seen[c] {
				return d, fmt.Errorf("invalid or duplicate Triple contract")
			}
			seen[c] = true
		}
	}
	if len(d.MappingCandidates) > 0 {
		references := make(map[string]bool, len(d.References))
		for _, ref := range d.References {
			references[ref.Interface] = true
		}
		for name, apps := range d.MappingCandidates {
			if !references[name] || len(apps) == 0 || len(apps) > 64 {
				return d, fmt.Errorf("invalid mapping candidates")
			}
			previous := ""
			for _, app := range apps {
				if len(validation.IsDNS1123Subdomain(app)) != 0 || app <= previous {
					return d, fmt.Errorf("invalid or unordered mapping application")
				}
				previous = app
			}
		}
	}
	if d.MetadataRevision != "" && (!d.Ready || d.Incarnation == "" || !validRevision.MatchString(d.MetadataRevision)) {
		return d, fmt.Errorf("invalid metadata revision or provider lifecycle")
	}
	if d.Incarnation != "" && !validInstance.MatchString(d.Incarnation) || d.Served != nil && !d.Served.valid() {
		return d, fmt.Errorf("invalid server counters")
	}
	if len(d.Reports) > 1024 {
		return d, fmt.Errorf("too many reports")
	}
	reported := map[string]bool{}
	for _, r := range d.Reports {
		if len(r.Route) > 256 || reported[r.Target] || len(r.Target) > 300 || !strings.HasPrefix(r.Target, "tri://") || r.Available < 0 || r.TimeoutMillis < 0 || len(r.Connection) > 32 {
			return d, fmt.Errorf("invalid target diagnostics")
		}
		if m := r.MetadataReads; m != nil && (m.Confirmed < 0 || m.Center < 0 || m.Direct < 0) {
			return d, fmt.Errorf("invalid metadata counters")
		}
		reported[r.Target] = true
		for _, res := range r.Resources {
			if len(res.Name) > 1024 || len(res.Version) > 1024 || len(res.Kind) > 10 || len(res.Status) > 32 || res.AcceptedAt < 0 {
				return d, fmt.Errorf("invalid resource diagnostics")
			}
		}
		for _, dest := range r.Destinations {
			if dest.LastHit != "" && !validReceipt.MatchString(dest.LastHit) || !dest.Logical.valid() || dest.ElapsedMicros < 0 || len(dest.Cluster) > 1024 || dest.Weight < 0 || dest.Weight > 4294967295 || dest.MaxRequests < 0 || dest.Errors < 0 || dest.Successful < 0 {
				return d, fmt.Errorf("invalid destination diagnostics")
			}
		}
	}
	return d, nil
}

// Resolve never uses a backend IP as a service target. Ambiguity is an
// authoritative withdrawal, distinct from an unavailable control channel.
func Resolve(refs []Contract, candidates []Binding) Snapshot {
	index := map[Contract]map[Binding]bool{}
	for _, b := range candidates {
		if index[b.Contract] == nil {
			index[b.Contract] = map[Binding]bool{}
		}
		index[b.Contract][b] = true
	}
	result := Snapshot{Bindings: []Binding{}}
	for _, c := range refs {
		possible := index[c]
		if len(possible) == 1 {
			for b := range possible {
				result.Bindings = append(result.Bindings, b)
			}
		} else {
			reason := "NoProvider"
			if len(possible) > 1 {
				reason = "Ambiguous"
			}
			result.Unresolved = append(result.Unresolved, Issue{Contract: c, Reason: reason})
		}
	}
	return result
}
