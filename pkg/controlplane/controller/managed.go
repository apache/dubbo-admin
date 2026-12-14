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
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/netip"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	authentication "k8s.io/api/authentication/v1"
	core "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"

	"github.com/apache/dubbo-admin/pkg/controlplane/istio"
	"github.com/apache/dubbo-admin/pkg/controlplane/workload"
)

const (
	Group          = "platform.dubbo.apache.org"
	Version        = "v1alpha1"
	manager        = "app.kubernetes.io/managed-by"
	controllerName = "dubbo-controller"
	accountKey     = "dubbo.apache.org/account"
	LeaseDuration  = 30 * time.Second
)

var Workloads = schema.GroupVersionResource{Group: Group, Version: Version, Resource: "dubboworkloads"}
var Policies = schema.GroupVersionResource{Group: Group, Version: Version, Resource: "dubbopolicies"}

const InstallationLabel = "dubbo.apache.org/installation"

type ZooKeeperReader interface {
	Members(application string, port uint32) (map[string]string, error)
	Root() string
}

// Platform runs in one cluster. A workload identity never chooses its own
// namespace, source, Service selector, Pod UID, account, or backend address.
type Platform struct {
	pendingLookups                          atomic.Int32
	metrics                                 metrics
	Installation                            string
	Federation                              *Federation
	Kube                                    kubernetes.Interface
	Dynamic                                 dynamic.Interface
	Namespace, Cluster, Network, NacosGroup string
	Nacos                                   Registry
	ZooKeeper                               ZooKeeperReader
	Now                                     func() time.Time
}

func (p *Platform) now() time.Time {
	if p.Now != nil {
		return p.Now().UTC()
	}
	return time.Now().UTC()
}

var errReviewUnavailable = errors.New("workload identity review unavailable")

func (p *Platform) authenticate(ctx context.Context, header string) (*core.Pod, error) {
	token, ok := strings.CutPrefix(header, "Bearer ")
	if !ok || token == "" {
		return nil, fmt.Errorf("missing workload bearer token")
	}
	review, err := p.Kube.AuthenticationV1().TokenReviews().Create(ctx, &authentication.TokenReview{Spec: authentication.TokenReviewSpec{
		Token: token, Audiences: []string{workload.Audience},
	}}, metav1.CreateOptions{})
	if err != nil {
		return nil, errReviewUnavailable
	}
	user := review.Status.User
	names := user.Extra["authentication.kubernetes.io/pod-name"]
	uids := user.Extra["authentication.kubernetes.io/pod-uid"]
	if !review.Status.Authenticated || review.Status.Error != "" || !slices.Contains(review.Status.Audiences, workload.Audience) ||
		len(names) != 1 || len(uids) != 1 || uids[0] == "" || len(validation.IsDNS1123Subdomain(names[0])) != 0 {
		return nil, fmt.Errorf("expected a pod-bound workload identity")
	}
	pod, err := p.Kube.CoreV1().Pods(p.Namespace).Get(ctx, names[0], metav1.GetOptions{})
	if err != nil && !apierrors.IsNotFound(err) {
		return nil, errReviewUnavailable
	}
	if err != nil || string(pod.UID) != uids[0] || user.Username != "system:serviceaccount:"+p.Namespace+":"+pod.Spec.ServiceAccountName ||
		pod.Spec.HostNetwork || pod.DeletionTimestamp != nil || pod.Labels[workload.Managed] != "true" || pod.Spec.ServiceAccountName == "" ||
		(pod.Status.Phase != core.PodRunning && pod.Status.Phase != core.PodPending) {
		return nil, fmt.Errorf("identity does not match an active managed Pod")
	}
	if pod.Status.Phase == core.PodPending || pod.Status.PodIP == "" {
		return nil, errReviewUnavailable
	}
	owner := metav1.GetControllerOf(pod)
	if owner == nil || owner.Kind != "ReplicaSet" {
		return nil, fmt.Errorf("expected a Deployment Pod")
	}
	rs, err := p.Kube.AppsV1().ReplicaSets(p.Namespace).Get(ctx, owner.Name, metav1.GetOptions{})
	if err != nil && !apierrors.IsNotFound(err) {
		return nil, errReviewUnavailable
	}
	if err != nil || owner.UID != rs.UID {
		return nil, fmt.Errorf("unknown ReplicaSet")
	}
	dep := metav1.GetControllerOf(rs)
	if dep == nil || dep.Kind != "Deployment" {
		return nil, fmt.Errorf("unknown Deployment")
	}
	deployment, err := p.Kube.AppsV1().Deployments(p.Namespace).Get(ctx, dep.Name, metav1.GetOptions{})
	if err != nil && !apierrors.IsNotFound(err) {
		return nil, errReviewUnavailable
	}
	if err != nil || deployment.UID != dep.UID || deployment.DeletionTimestamp != nil {
		return nil, fmt.Errorf("inactive Deployment")
	}
	// Verify against the immutable ReplicaSet template as old replicas may be draining.
	tmpl := rs.Spec.Template
	for _, key := range []string{workload.Service, workload.Source, workload.Managed, accountKey} {
		if tmpl.Labels[key] != pod.Labels[key] || tmpl.Labels[key] == "" {
			return nil, fmt.Errorf("mismatched workload labels")
		}
	}
	if tmpl.Annotations[workload.Application] != pod.Annotations[workload.Application] {
		return nil, fmt.Errorf("mismatched workload application")
	}
	if pod.Labels[accountKey] != pod.Spec.ServiceAccountName {
		return nil, fmt.Errorf("mismatched workload account")
	}
	return pod, nil
}

func (p *Platform) Sync(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	p.metrics.requests.Add(1)
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, workload.MaxBytes))
	if err != nil {
		http.Error(w, "invalid request size", http.StatusRequestEntityTooLarge)
		return
	}
	d, err := workload.Parse(data)
	if err != nil {
		http.Error(w, "invalid workload declaration", http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 6*time.Second)
	defer cancel()
	pod, err := p.authenticate(ctx, r.Header.Get("Authorization"))
	if err != nil {
		if errors.Is(err, errReviewUnavailable) {
			p.metrics.failed.Add(1)
			http.Error(w, errReviewUnavailable.Error(), http.StatusServiceUnavailable)
			return
		}
		p.metrics.denied.Add(1)
		http.Error(w, "workload identity denied", http.StatusForbidden)
		return
	}
	snapshot, err := p.Exchange(ctx, pod, d)
	if err != nil {
		p.metrics.failed.Add(1)
		log.Printf("workload %s/%s: %v", pod.Namespace, pod.Name, err)
		http.Error(w, "workload synchronization failed", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(snapshot)
}

// Record is stored under the Pod UID and garbage collected with its owning Pod.
// An opaque correlation key, never a dial address. Only authenticated Pod status
// supplies the IP. Hash network-order address bytes followed by the workload port.
func endpointKey(ip string, port int32) string {
	addr, err := netip.ParseAddr(ip)
	if err != nil || port < 1 || port > 65535 {
		return ""
	}
	digest := sha256.Sum256(append(addr.Unmap().AsSlice(), byte(port>>8), byte(port)))
	return fmt.Sprintf("%x", digest[:16])
}

type Record struct {
	EndpointKey string               `json:"endpointKey,omitempty"`
	Declaration workload.Declaration `json:"declaration"`
	Pod         string               `json:"pod"`
	UID         string               `json:"uid"`
	Service     string               `json:"service"`
	ServicePort int32                `json:"servicePort,omitempty"`
	ServiceUID  string               `json:"serviceUid,omitempty"`
	Source      string               `json:"source"`
	Account     string               `json:"account"`
	Expires     time.Time            `json:"expires"`
}

func (p *Platform) Exchange(ctx context.Context, pod *core.Pod, d workload.Declaration) (workload.Snapshot, error) {
	var empty workload.Snapshot
	name, source := pod.Labels[workload.Service], pod.Labels[workload.Source]
	// By default an external registry identity must match the logical Service.
	// An alias must be pinned by the authenticated Deployment template.
	app := pod.Annotations[workload.Application]
	if app == "" && source != istio.SourceKubernetes {
		app = name
	}
	if pod.Namespace != p.Namespace || len(validation.IsDNS1035Label(name)) != 0 || len(name) > 54 ||
		!availableSource(source, p.Nacos != nil, p.ZooKeeper != nil) || (app != "" && d.Application != app) {
		return empty, fmt.Errorf("invalid service binding or unavailable discovery source")
	}
	record := Record{Declaration: d, Pod: pod.Name, UID: string(pod.UID), Service: name, Source: source,
		Account: pod.Spec.ServiceAccountName, Expires: p.now().Add(LeaseDuration)}
	if !d.Stopping && len(d.Providers) > 0 {
		if d.MetadataRevision != "" {
			record.EndpointKey = endpointKey(pod.Status.PodIP, d.Port)
		}
		if err := p.ensureService(ctx, &record); err != nil {
			return empty, err
		}
	}
	if err := p.store(ctx, pod, record); err != nil {
		return empty, err
	}
	if d.Stopping || len(d.References) == 0 {
		return workload.Snapshot{Bindings: []workload.Binding{}, MetadataProtocol: workload.RevisionProtocol}, nil
	}
	records, err := p.Records(ctx)
	if err != nil {
		return empty, err
	}
	index, err := p.mappingIndex(ctx, records)
	if err != nil {
		return empty, err
	}
	return index.resolve(record), nil
}

func (p *Platform) store(ctx context.Context, pod *core.Pod, r Record) error {
	client := p.Dynamic.Resource(Workloads).Namespace(p.Namespace)
	obj, err := client.Get(ctx, r.UID, metav1.GetOptions{})
	create := apierrors.IsNotFound(err)
	if !create && err != nil {
		return err
	}
	if create {
		if r.Declaration.Stopping {
			return nil
		}
		obj = &unstructured.Unstructured{Object: map[string]any{"apiVersion": Group + "/" + Version, "kind": "DubboWorkload"}}
		obj.SetNamespace(p.Namespace)
		obj.SetName(r.UID)
		obj.SetLabels(map[string]string{manager: controllerName, workload.Service: r.Service})
		owner := metav1.NewControllerRef(pod, core.SchemeGroupVersion.WithKind("Pod"))
		owner.BlockOwnerDeletion = nil
		obj.SetOwnerReferences([]metav1.OwnerReference{*owner})
	} else {
		if !metav1.IsControlledBy(obj, pod) || obj.GetLabels()[manager] != controllerName || obj.GetDeletionTimestamp() != nil {
			return fmt.Errorf("foreign workload record")
		}
		if r.Declaration.Stopping {
			uid, rv := obj.GetUID(), obj.GetResourceVersion()
			return client.Delete(ctx, r.UID, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &uid, ResourceVersion: &rv}})
		}
		old, err := decodeRecord(obj)
		if err != nil {
			return err
		}
		if old.Service != r.Service || old.UID != r.UID || old.Source != r.Source || old.Account != r.Account || old.Declaration.Application != r.Declaration.Application || old.Declaration.Port != r.Declaration.Port {
			return fmt.Errorf("workload identity changed during the Pod lifetime")
		}
		if old.ServiceUID == r.ServiceUID && old.EndpointKey == r.EndpointKey && old.ServicePort == r.ServicePort && old.Expires.After(p.now().Add(LeaseDuration/2)) && reflect.DeepEqual(old.Declaration, r.Declaration) {
			return nil
		}
	}
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	var spec map[string]any
	if err = json.Unmarshal(b, &spec); err != nil {
		return err
	}
	obj.Object["spec"] = spec
	if create {
		_, err = client.Create(ctx, obj, metav1.CreateOptions{})
	} else {
		_, err = client.Update(ctx, obj, metav1.UpdateOptions{})
	}
	return err
}

func decodeRecord(obj *unstructured.Unstructured) (Record, error) {
	var r Record
	data, err := json.Marshal(obj.Object["spec"])
	if err != nil {
		return r, err
	}
	err = json.Unmarshal(data, &r)
	if err == nil && (r.UID != obj.GetName() || r.Service != obj.GetLabels()[workload.Service] || obj.GetLabels()[manager] != controllerName) {
		return r, fmt.Errorf("workload record has invalid ownership")
	}
	return r, err
}

func (p *Platform) Records(ctx context.Context) ([]Record, error) {
	records, err := p.Dynamic.Resource(Workloads).Namespace(p.Namespace).List(ctx, metav1.ListOptions{LabelSelector: labels.Set{manager: controllerName}.String()})
	if err != nil {
		return nil, err
	}
	result := make([]Record, 0, len(records.Items))
	for i := range records.Items {
		r, err := decodeRecord(&records.Items[i])
		if err != nil {
			return nil, err
		}
		if r.Expires.After(p.now()) && !r.Declaration.Stopping {
			result = append(result, r)
		}
	}
	return result, nil
}

func (p *Platform) ensureService(ctx context.Context, r *Record) error {
	name := r.Service
	if istio.RegistryFor(r.Source) != "" {
		// Only for inbound listener generation. The logical hostname is a
		// ServiceEntry and never shares an Istio host with a native Service.
		name = "inbound-" + name
	}
	identity := map[string]string{workload.Managed: "true", workload.Service: r.Service, workload.Source: r.Source, accountKey: r.Account}
	service := &core.Service{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: p.Namespace,
		Labels:      map[string]string{manager: controllerName, workload.Service: r.Service, workload.Source: r.Source},
		Annotations: map[string]string{"networking.istio.io/exportTo": ".", workload.Application: r.Declaration.Application}},
		Spec: core.ServiceSpec{Selector: identity, Ports: []core.ServicePort{{Name: "grpc-triple", Protocol: core.ProtocolTCP,
			Port: r.Declaration.Port, TargetPort: intstr.FromInt32(r.Declaration.Port)}}}}
	if p.Installation != "" {
		service.Labels[InstallationLabel] = p.Installation
	}
	services := p.Kube.CoreV1().Services(p.Namespace)
	if r.Source == istio.SourceKubernetes {
		other, err := services.Get(ctx, "inbound-"+r.Service, metav1.GetOptions{})
		if (err == nil && other.Labels[workload.Service] == r.Service) || (err != nil && !apierrors.IsNotFound(err)) {
			return fmt.Errorf("service already has an independent endpoint authority")
		}
	} else {
		_, err := services.Get(ctx, r.Service, metav1.GetOptions{})
		if !apierrors.IsNotFound(err) {
			return fmt.Errorf("native Service conflicts with registry host or is unreadable")
		}
		service.Annotations["networking.istio.io/exportTo"] = "~"
	}
	current, err := services.Get(ctx, name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		current, err = services.Create(ctx, service, metav1.CreateOptions{FieldManager: controllerName})
	}
	if err != nil {
		return err
	}
	live, ok := serviceBinding(current)
	if !ok || current.Labels[manager] == controllerName && current.Labels[InstallationLabel] != p.Installation || live.UID == "" || live.DeletionTimestamp != nil || live.Labels[workload.Service] != r.Service || live.Labels[workload.Source] != r.Source ||
		live.Annotations[workload.Application] != r.Declaration.Application ||
		current.Spec.PublishNotReadyAddresses || !reflect.DeepEqual(current.Spec.Selector, identity) || len(current.Spec.Ports) != 1 ||
		current.Spec.Ports[0].Port <= 0 || (current.Labels[manager] == controllerName && current.Spec.Ports[0].Port != r.Declaration.Port) || current.Spec.Ports[0].TargetPort != intstr.FromInt32(r.Declaration.Port) ||
		current.Spec.Ports[0].Protocol != core.ProtocolTCP || !(current.Spec.Ports[0].Name == "grpc" || strings.HasPrefix(current.Spec.Ports[0].Name, "grpc-")) ||
		current.Annotations["networking.istio.io/exportTo"] != service.Annotations["networking.istio.io/exportTo"] {
		return fmt.Errorf("refusing to take over conflicting Service %s/%s", p.Namespace, name)
	}
	r.ServicePort = live.Spec.Ports[0].Port
	r.ServiceUID = string(live.UID)
	return nil
}
