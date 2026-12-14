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
	"context"
	"encoding/json"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	wire "github.com/apache/dubbo-admin/api/workload/v2"
)

type v2Service struct {
	wire.UnimplementedWorkloadServer
	agent *Agent
}

func registerV2(s grpc.ServiceRegistrar, agent *Agent) {
	wire.RegisterWorkloadServer(s, &v2Service{agent: agent})
}

func (s *v2Service) Sync(ctx context.Context, in *wire.SyncRequest) (*wire.SyncResponse, error) {
	// Translate explicitly. The controller accepts strict JSON with numeric int64s,
	// not the quoted int64s of protobuf JSON or unknown fields from newer clients.
	data, err := json.Marshal(declarationV2(in))
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "invalid declaration")
	}
	result, err := s.agent.exchange(ctx, data)
	if err != nil {
		return nil, err
	}
	return responseV2(result.Snapshot), nil
}

func contractsV2(in []*wire.Contract) []Contract {
	out := make([]Contract, 0, len(in))
	for _, c := range in {
		out = append(out, Contract{Interface: c.GetInterfaceName(), Protocol: c.GetProtocol(), Group: c.GetGroup(), Version: c.GetVersion()})
	}
	return out
}

func callsV2(c *wire.Calls) Calls {
	return Calls{Successful: c.GetSuccessful(), Errors: c.GetErrors(), ElapsedMicros: c.GetElapsedMicros()}
}

func declarationV2(in *wire.SyncRequest) Declaration {
	d := Declaration{
		Application: in.Application, Port: in.Port, Incarnation: in.Incarnation, SDKVersion: in.SdkVersion,
		Capabilities: in.Capabilities, Started: in.Started, Ready: in.Ready, Stopping: in.Stopping,
		Providers: contractsV2(in.Providers), References: contractsV2(in.References),
		MetadataRevision: in.MetadataRevision, MappingCandidates: make(map[string][]string, len(in.MappingCandidates)),
	}
	if in.Served != nil {
		calls := callsV2(in.Served)
		d.Served = &calls
	}
	for name, apps := range in.MappingCandidates {
		d.MappingCandidates[name] = apps.GetNames()
	}
	for _, r := range in.Reports {
		report := Report{Route: r.Route, Target: r.Target, Connection: r.Connection, Available: int(r.Available), Ready: r.Ready, TimeoutMillis: r.TimeoutMillis}
		if m := r.MetadataReads; m != nil {
			report.MetadataReads = &MetadataReads{Confirmed: m.Confirmed, Center: m.Center, Direct: m.Direct}
		}
		for _, v := range r.Resources {
			report.Resources = append(report.Resources, ResourceReport{Kind: v.Kind, Name: v.Name, Status: v.Status, Version: v.Version, AcceptedAt: v.AcceptedAt})
		}
		for _, v := range r.Destinations {
			report.Destinations = append(report.Destinations, DestinationReport{
				Cluster: v.Cluster, Weight: v.Weight, MaxRequests: v.MaxRequests, LastHit: v.LastHit,
				Successful: v.Successful, Errors: v.Errors, ElapsedMicros: v.ElapsedMicros, Logical: callsV2(v.Logical),
			})
		}
		d.Reports = append(d.Reports, report)
	}
	return d
}

func contractV2(c Contract) *wire.Contract {
	return &wire.Contract{InterfaceName: c.Interface, Group: c.Group, Version: c.Version, Protocol: c.Protocol}
}

func responseV2(snapshot Snapshot) *wire.SyncResponse {
	out := &wire.SyncResponse{Complete: true, MetadataProtocol: snapshot.MetadataProtocol}
	for _, b := range snapshot.Bindings {
		v := &wire.Binding{Contract: contractV2(b.Contract), Target: b.Target, Application: b.Application}
		if b.GatewayAddress != "" {
			v.GatewayAddress = &b.GatewayAddress
		}
		if b.GatewayIdentity != "" {
			v.GatewayIdentity = &b.GatewayIdentity
		}
		out.Bindings = append(out.Bindings, v)
	}
	for _, issue := range snapshot.Unresolved {
		out.Unresolved = append(out.Unresolved, &wire.Issue{Contract: contractV2(issue.Contract), Reason: issue.Reason})
	}
	if snapshot.MetadataProtocol == RevisionProtocol {
		out.MetadataRevisions = make(map[string]*wire.RevisionSet, len(snapshot.MetadataRevisions))
		for target, h := range snapshot.MetadataRevisions {
			out.MetadataRevisions[target] = &wire.RevisionSet{Application: h.Application, Generation: h.Generation, Revisions: h.Revisions, Authority: h.Authority, Members: h.Members}
		}
	}
	return out
}
