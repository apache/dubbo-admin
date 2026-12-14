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

package controller

import (
	"context"
	"fmt"
	"time"
)

// Projection exposes the lease and routing intent. A current snapshot alone
// says nothing about gateway reachability or data plane convergence.
type Projection struct {
	Clients   *GatewayClients `json:"clients,omitempty"`
	Cluster   string          `json:"cluster"`
	Gateway   string          `json:"gateway"`
	Service   string          `json:"service"`
	Revision  int64           `json:"revision"`
	RouteName string          `json:"routeName,omitempty"`
	Routes    int             `json:"routes"`
}

type BridgeStatus struct {
	Peer  string       `json:"peer,omitempty"`
	Sides []BridgeSide `json:"sides"`
}
type BridgeSide struct {
	Direction string       `json:"direction"`
	State     string       `json:"state"`
	Issued    *time.Time   `json:"issued,omitempty"`
	Expires   *time.Time   `json:"expires,omitempty"`
	Items     []Projection `json:"items"`
}

func (p *Platform) Bridges(ctx context.Context) (BridgeStatus, error) {
	result := BridgeStatus{Sides: []BridgeSide{}}
	if p.Federation == nil {
		return result, nil
	}
	f, err := p.effectiveLink(ctx)
	if err != nil {
		return result, err
	}
	result.Peer = f.Remote.Cluster
	now := p.now()
	for _, side := range []string{"export", "import"} {
		status := BridgeSide{Direction: side, State: "Missing", Items: []Projection{}}
		obj, snapshot, err := p.bridgeRecord(ctx, side)
		if err != nil {
			return result, err
		}
		if obj != nil {
			// Validate exported records using the same checks their recipient uses.
			recipient := *f
			if side == "export" {
				recipient.Local, recipient.Remote = f.Remote, f.Local
			}
			expiry := snapshot.Issued.Add(bridgeLease)
			status.Issued, status.Expires = &snapshot.Issued, &expiry
			status.State = "Current"
			if !now.Before(expiry) {
				status.State = "Expired"
			} else if _, _, err := recipient.consume(now, snapshot); err != nil {
				status.State = "Invalid"
			}
			var clients map[string][]Record
			if side == "import" && status.State == "Current" && len(snapshot.Offers) > 0 {
				clients, err = p.gatewayClients(ctx)
				if err != nil {
					return result, err
				}
			}
			for _, offer := range snapshot.Offers {
				item := Projection{Cluster: snapshot.Recipient, Service: offer.Service, Gateway: snapshot.Gateway, Revision: offer.Revision, RouteName: offer.RouteName, Routes: len(offer.Routes)}
				if clients != nil {
					gateway := Grant{Service: offer.Service, Account: offer.Account}.gateway(f.Remote, f.Local.Namespace, offer)
					target := fmt.Sprintf("tri://%s:%d", gateway.Host(), offer.Port)
					item.Clients = gatewayCoverage(clients[target], target, gateway.Host(), offer)
				}
				status.Items = append(status.Items, item)
			}
		}
		result.Sides = append(result.Sides, status)
	}
	return result, nil
}

// GatewayClients describes local consumers only. Receipts are not correlated
// with remote workload records and never cross the management link.
type GatewayClients struct {
	Expected    int `json:"expected"`
	Matched     int `json:"matched"`
	Rejected    int `json:"rejected"`
	WithSuccess int `json:"withSuccess"`
	WithErrors  int `json:"withErrors"`
}

func (p *Platform) gatewayClients(ctx context.Context) (map[string][]Record, error) {
	records, err := p.Records(ctx)
	if err != nil {
		return nil, err
	}
	index, err := p.mappingIndex(ctx, records)
	if err != nil {
		return nil, err
	}
	byTarget := map[string][]Record{}
	for _, record := range records {
		seen := map[string]bool{}
		for _, binding := range index.resolve(record).Bindings {
			if binding.GatewayAddress != "" && !seen[binding.Target] {
				seen[binding.Target] = true
				byTarget[binding.Target] = append(byTarget[binding.Target], record)
			}
		}
	}
	return byTarget, nil
}

func gatewayCoverage(clients []Record, target, host string, offer Offer) *GatewayClients {
	out := &GatewayClients{Expected: len(clients)}
	expected := map[string]int64{}
	for _, route := range offer.Routes {
		expected[route.Subset] = int64(route.Weight)
	}
	for _, client := range clients {
		if !supportsManagedPolicy(client.Declaration.SDKVersion, client.Declaration.Capabilities) {
			continue
		}
		for _, report := range client.Declaration.Reports {
			if report.Target != target {
				continue
			}
			state, _ := accepted(report)
			if state == "Rejected" {
				out.Rejected++
			}
			if state != "Ready" || (offer.Revision != 0 && offer.RouteName == "") || (offer.RouteName != "" && offer.RouteName != report.Route) ||
				!matchesDestinations(report, host, offer.Port, offer.TimeoutMillis, offer.MaxRequests, expected) {
				break
			}
			out.Matched++
			success, failed := false, false
			for _, d := range report.Destinations {
				if d.Weight == 0 {
					continue
				}
				success = success || (d.Successful > 0 && d.Logical.Successful > 0 && d.LastHit != "")
				failed = failed || d.Errors > 0 || d.Logical.Errors > 0
			}
			if success {
				out.WithSuccess++
			}
			if failed {
				out.WithErrors++
			}
			break
		}
	}
	return out
}
