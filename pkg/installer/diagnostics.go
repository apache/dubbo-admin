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

package installer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"

	"k8s.io/client-go/rest"

	"github.com/apache/dubbo-admin/pkg/controlplane/controller"
)

// Use the same protected API a console operator sees. Never include a response
// body, object dump, service address or authentication material in diagnostics.
func readConsole[T any](ctx context.Context, client *http.Client, origin, cluster, resource string) (T, error) {
	var zero T
	failure := fmt.Errorf("Admin %s unavailable for %s", resource, cluster)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, origin+"/api/v1/control-plane/targets/"+cluster+"/"+resource, nil)
	if err != nil {
		return zero, failure
	}
	resp, err := client.Do(req)
	if err != nil {
		return zero, failure
	}
	defer resp.Body.Close()
	var result struct {
		Code string
		Data T
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&result) != nil || result.Code != "Success" {
		return zero, failure
	}
	return result.Data, nil
}

func (m manager) diagnoseSites(ctx context.Context, cfg *rest.Config, sites []sitePlan) error {
	var problems []error
	for _, s := range sites {
		if err := s.manager.status(ctx, s.prior, true); err != nil {
			problems = append(problems, fmt.Errorf("%s: %w", s.options.Cluster, err))
		}
	}
	if sites[0].options.Federation != nil && !sites[0].options.Federation.Link.Console {
		fmt.Fprintln(m.out, "Use the topology file for console and gateway diagnostics.")
		return errors.Join(problems...)
	}
	err := m.withConsole(ctx, cfg, func(client *http.Client, origin string) error {
		for _, site := range sites {
			if err := diagnoseTraffic(ctx, m.out, client, origin, site.options); err != nil {
				problems = append(problems, err)
			}
		}
		return nil
	})
	return errors.Join(append(problems, err)...)
}

func diagnoseTraffic(ctx context.Context, w io.Writer, client *http.Client, origin string, o Options) error {
	fmt.Fprintf(w, "Traffic in %s/%s\n", o.Cluster, o.Apps)
	services, serviceErr := readConsole[[]controller.ServiceView](ctx, client, origin, o.Cluster, "services")
	mappings, bindingErr := readConsole[[]controller.MappingView](ctx, client, origin, o.Cluster, "bindings")
	if serviceErr == nil {
		fmt.Fprintf(w, "Services %d\n", len(services))
		for _, s := range services {
			ready, registered, available := 0, 0, 0
			for _, i := range s.Instances {
				if i.Ready {
					ready++
				}
				if i.Registered {
					registered++
				}
				if i.Available {
					available++
				}
			}
			fmt.Fprintf(w, "  %s source=%s instances=%d ready=%d registered=%d available=%d sourceUnavailable=%t conflictOrError=%t\n", strconv.QuoteToASCII(s.Binding.Name), strconv.QuoteToASCII(s.Binding.Source.Type), len(s.Instances), ready, registered, available, s.RegistryUnavailable(), s.Error != "")
			c := s.Coverage
			fmt.Fprintf(w, "    revision=%d writtenState=%q observedRevision=%d subscribed=%d matched=%d rejected=%d verified=%d\n", s.Policy.Current.Number, s.Policy.Status.State, s.Policy.Status.Observed, c.Expected, c.Matched, c.Rejected, c.Verified)
			states, hits := map[string]int{}, map[string]int{}
			var confirmed, center, direct int64
			versions := map[string]bool{}
			for _, instance := range s.Instances {
				if instance.MetadataRevision != "" {
					versions[instance.MetadataRevision] = true
				}
			}
			for _, app := range c.Clients {
				if app.Report != nil && app.Report.MetadataReads != nil {
					reads := app.Report.MetadataReads
					confirmed += reads.Confirmed
					center += reads.Center
					direct += reads.Direct
				}
				states[app.State]++
				for _, hit := range app.Hits {
					hits[hit.State]++
				}
			}
			fmt.Fprintf(w, "    metadataRevisions=%d confirmed=%d centerReads=%d directReads=%d\n", len(versions), confirmed, center, direct)
			printCounts(w, "    clients", states)
			printCounts(w, "    RPC receipts", hits)
		}
	}
	if bindingErr == nil {
		states := map[string]int{}
		for _, v := range mappings {
			states[v.State]++
		}
		printCounts(w, "  bindings", states)
	}
	var bridgeErr error
	if o.Federation != nil {
		var bridges controller.BridgeStatus
		bridges, bridgeErr = readConsole[controller.BridgeStatus](ctx, client, origin, o.Cluster, "bridges")
		for _, s := range bridges.Sides {
			fmt.Fprintf(w, "  gateway %q lease=%q services=%d\n", s.Direction, s.State, len(s.Items))
			for _, p := range s.Items {
				fmt.Fprintf(w, "    %q revision=%d routes=%d", p.Service, p.Revision, p.Routes)
				if c := p.Clients; c != nil {
					fmt.Fprintf(w, " clients=%d matched=%d rejected=%d withSuccess=%d withErrors=%d", c.Expected, c.Matched, c.Rejected, c.WithSuccess, c.WithErrors)
				}
				fmt.Fprintln(w)
			}
		}
	}
	return errors.Join(serviceErr, bindingErr, bridgeErr)
}

func printCounts(w io.Writer, name string, counts map[string]int) {
	if len(counts) == 0 {
		return
	}
	keys := make([]string, 0, len(counts))
	for k := range counts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	fmt.Fprint(w, name)
	for _, k := range keys {
		fmt.Fprintf(w, " %q=%d", k, counts[k])
	}
	fmt.Fprintln(w)
}
