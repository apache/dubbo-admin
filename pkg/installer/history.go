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
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sort"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/apache/dubbo-admin/pkg/controlplane/controller"
	"github.com/apache/dubbo-admin/pkg/controlplane/workload"
)

const historyLimit = 64 << 20
const historyAPI = controller.Group + "/" + controller.Version

// Only durable user intent belongs here. Never persist projected tokens,
// admission secrets, transient endpoints, workload leases or observed status.
type historyEntry struct {
	Kind string
	Name string
	Spec json.RawMessage
}
type siteHistory struct {
	Cluster, Namespace, UID, System, Release string
	Entries                                  []historyEntry
}
type historyArchive struct {
	API    string
	Sites  []siteHistory
	SHA256 string
}

func (a historyArchive) digest() string {
	a.SHA256 = ""
	data, _ := json.Marshal(a)
	return fmt.Sprintf("%x", sha256.Sum256(data))
}
func historyLabels(o Options) map[string]string {
	return map[string]string{controller.InstallationLabel: o.Namespace, "app.kubernetes.io/managed-by": "dubbo-controller"}
}
func (s sitePlan) scope(ctx context.Context) (siteHistory, error) {
	o := s.prior.Current
	ns, err := s.manager.get(ctx, resourceID{"v1", "Namespace", "", o.Apps})
	if err != nil || ns == nil || ns.GetUID() == "" || ns.GetDeletionTimestamp() != nil {
		return siteHistory{}, fmt.Errorf("cannot identify namespace %s on %s", o.Apps, o.Cluster)
	}
	return siteHistory{Cluster: o.Cluster, Namespace: o.Apps, UID: string(ns.GetUID()), System: o.Namespace, Release: s.prior.Version}, nil
}
func (s sitePlan) snapshot(ctx context.Context) (siteHistory, error) {
	sc, err := s.scope(ctx)
	if err != nil {
		return sc, err
	}
	selector := labels.SelectorFromSet(historyLabels(s.prior.Current))
	for _, kind := range []string{"DubboPolicy", "DubboBinding"} {
		id := resourceID{historyAPI, kind, sc.Namespace, ""}
		list, err := s.manager.api(id).List(ctx, metav1.ListOptions{LabelSelector: selector.String()})
		if err != nil {
			return sc, fmt.Errorf("backup %s: %w", kind, err)
		}
		for i := range list.Items {
			obj := &list.Items[i]
			if obj.GetKind() != kind || obj.GetNamespace() != sc.Namespace || obj.GetDeletionTimestamp() != nil || !selector.Matches(labels.Set(obj.GetLabels())) {
				return sc, fmt.Errorf("unexpected record for %s", kind)
			}
			spec, err := json.Marshal(obj.Object["spec"])
			if err != nil {
				return sc, err
			}
			sc.Entries = append(sc.Entries, historyEntry{kind, obj.GetName(), spec})
		}
	}
	sort.Slice(sc.Entries, func(i, j int) bool {
		left, right := sc.Entries[i], sc.Entries[j]
		return left.Kind+left.Name < right.Kind+right.Name
	})
	return sc, nil
}
func (f *flags) histories(ctx context.Context, action string, sites []sitePlan) error {
	if action == "restore" {
		return f.restore(ctx, sites)
	}
	archive := historyArchive{API: historyAPI}
	for _, s := range sites {
		sc, err := s.snapshot(ctx)
		if err != nil {
			return err
		}
		archive.Sites = append(archive.Sites, sc)
	}
	archive.SHA256 = archive.digest()
	data, err := json.Marshal(archive)
	if err != nil || len(data) > historyLimit {
		return fmt.Errorf("cannot encode backup within size limit")
	}
	file := f.snapshot
	if file == "" {
		file = fmt.Sprintf("dubbo-%s-%s.json", sites[0].prior.Current.Cluster, time.Now().UTC().Format("20060102T150405.000000000Z"))
	}
	out, err := os.OpenFile(file, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	if _, err = out.Write(data); err == nil {
		err = out.Sync()
	}
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(file)
		return err
	}
	fmt.Fprintf(sites[0].manager.out, "Saved governance histories for %d site(s) to %s\n", len(sites), file)
	return nil
}

func (f *flags) restore(ctx context.Context, sites []sitePlan) error {
	if !f.yes || f.snapshot == "" {
		return fmt.Errorf("restore requires --snapshot and --yes")
	}
	file, err := os.Open(f.snapshot)
	if err != nil {
		return err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, historyLimit+1))
	var archive historyArchive
	if err != nil || len(data) > historyLimit || workload.Decode(bytes.NewReader(data), &archive) != nil || archive.API != historyAPI || archive.SHA256 != archive.digest() || len(archive.Sites) != len(sites) {
		return fmt.Errorf("invalid governance backup, checksum or schema")
	}
	// Validate every site and every conflict before the first create. If an
	// object races us, Create fails and a retry skips already restored records.
	var writes []func() error
	for i, s := range sites {
		sc, err := s.scope(ctx)
		if err != nil {
			return err
		}
		stored := archive.Sites[i]
		if sc.Cluster != stored.Cluster || sc.UID != stored.UID || sc.Namespace != stored.Namespace || sc.System != stored.System || sc.Release != stored.Release {
			return fmt.Errorf("backup release or installation identity mismatch on %s", sc.Cluster)
		}
		seen := map[resourceID]bool{}
		for _, e := range stored.Entries {
			id := resourceID{historyAPI, e.Kind, sc.Namespace, e.Name}
			if seen[id] || len(validation.IsDNS1123Label(id.Name)) != 0 || len(e.Spec) > workload.MaxBytes {
				return fmt.Errorf("invalid or duplicate backup record")
			}
			seen[id] = true
			tags := historyLabels(s.prior.Current)
			switch e.Kind {
			case "DubboPolicy":
				var state controller.PolicyState
				if workload.Decode(bytes.NewReader(e.Spec), &state) != nil || state.ServiceUID == "" || !state.HasIntent() {
					return fmt.Errorf("invalid policy for %s", id)
				}
				svc, err := s.manager.get(ctx, resourceID{"v1", "Service", sc.Namespace, e.Name})
				if err != nil {
					return err
				}
				if svc == nil {
					svc, err = s.manager.get(ctx, resourceID{"v1", "Service", sc.Namespace, "inbound-" + e.Name})
				}
				if err != nil || svc == nil || svc.GetDeletionTimestamp() != nil || string(svc.GetUID()) != state.ServiceUID {
					return fmt.Errorf("service identity changed for %s", id)
				}
				tags[workload.Service] = id.Name
			case "DubboBinding":
				var mapping controller.Mapping
				if workload.Decode(bytes.NewReader(e.Spec), &mapping) != nil || mapping.Current.Number < 1 || !mapping.MatchesName(e.Name) {
					return fmt.Errorf("invalid binding for %s", id)
				}
			default:
				return fmt.Errorf("unexpected governance kind")
			}
			obj := id.object()
			obj.SetLabels(tags)
			var spec map[string]any
			if err := json.Unmarshal(e.Spec, &spec); err != nil {
				return err
			}
			obj.Object["spec"] = spec
			live, err := s.manager.get(ctx, id)
			if err != nil {
				return err
			}
			if live != nil {
				raw, _ := json.Marshal(live.Object["spec"])
				if live.GetDeletionTimestamp() != nil || !labels.SelectorFromSet(tags).Matches(labels.Set(live.GetLabels())) || !bytes.Equal(raw, e.Spec) {
					return fmt.Errorf("refusing to replace %s", id)
				}
				continue
			}
			writes = append(writes, func() error {
				_, err := s.manager.api(id).Create(ctx, obj, metav1.CreateOptions{})
				return err
			})
		}
	}
	for _, write := range writes {
		if err := write(); err != nil {
			return err
		}
	}
	fmt.Fprintf(sites[0].manager.out, "Restored %d missing record(s)\n", len(writes))
	return nil
}
