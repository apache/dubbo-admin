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
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"

	admission "k8s.io/api/admission/v1"
	apps "k8s.io/api/apps/v1"
	core "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/utils/ptr"

	"github.com/apache/dubbo-admin/pkg/controlplane/istio"
	"github.com/apache/dubbo-admin/pkg/controlplane/workload"
)

const (
	injectionTemplate = "inject.istio.io/templates"
	controllerCA      = "dubbo-workload-ca"
	agentDir          = "/var/run/dubbo"
	identityDir       = "/var/run/dubbo-identity"
	workloadSocketEnv = "DUBBO_XDS_MANAGED_SOCKET"
	workloadNameEnv   = "DUBBO_XDS_MANAGED_APPLICATION"
	reportAnnotation  = "dubbo.apache.org/injected-metadata"
	reportPrefix      = "DUBBO_XDS_MANAGED_REPORT_"
	managedAnnotation = "dubbo.apache.org/injected"
)

type Injector struct {
	ReportBackend, ReportSecret                           string
	PullSecret                                            string
	Namespace, Image, Endpoint                            string
	Source                                                string
	ZooKeeperAddress, ZooKeeperSecret, Cluster            string
	NacosAddress, NacosSecret, NacosGroup, NacosNamespace string
}

func (i Injector) ValidateReport() error {
	if i.ReportSecret != "" && (len(validation.IsDNS1123Subdomain(i.ReportSecret)) != 0 || i.ReportSecret == i.ZooKeeperSecret || i.ReportSecret == i.NacosSecret || i.ReportSecret == i.PullSecret) {
		return fmt.Errorf("invalid or shared SDK metadata Secret")
	}
	switch i.ReportBackend {
	case "", "disabled":
		if i.ReportSecret == "" {
			return nil
		}
	case "nacos":
		if i.NacosAddress != "" && (i.NacosSecret == "" || i.ReportSecret != "") {
			return nil
		}
	case "zookeeper":
		if i.ZooKeeperAddress != "" && (i.ZooKeeperSecret == "" || i.ReportSecret != "") {
			return nil
		}
	}
	return fmt.Errorf("invalid SDK metadata backend or missing credentials")
}

func (i Injector) reportEnv() []core.EnvVar {
	var address string
	switch i.ReportBackend {
	case "nacos":
		address = i.NacosAddress
	case "zookeeper":
		address = i.ZooKeeperAddress
	default:
		return nil
	}
	env := []core.EnvVar{{Name: reportPrefix + "ADDRESS", Value: i.ReportBackend + "://" + address}}
	if i.ReportBackend == "nacos" && i.NacosNamespace != "" {
		env = append(env, core.EnvVar{Name: reportPrefix + "NAMESPACE", Value: i.NacosNamespace})
	}
	if i.ReportSecret != "" {
		for _, key := range []string{"USERNAME", "PASSWORD"} {
			ref := &core.SecretKeySelector{LocalObjectReference: core.LocalObjectReference{Name: i.ReportSecret}, Key: strings.ToUpper(i.ReportBackend) + "_" + key}
			env = append(env, core.EnvVar{Name: reportPrefix + key, ValueFrom: &core.EnvVarSource{SecretKeyRef: ref}})
		}
	}
	return env
}

// Update only our reserved environment variables. Preserve unknown fields on user variables.
func (i Injector) reportPatches(app core.Container, index int, annotations map[string]string, existing bool) []patch {
	path := fmt.Sprintf("/spec/template/spec/containers/%d/env", index)
	var current []core.EnvVar
	var remove []patch
	for j, v := range app.Env {
		if strings.HasPrefix(v.Name, reportPrefix) {
			if !existing || annotations[reportAnnotation] != "v1" {
				return nil
			}
			current = append(current, v)
			remove = append(remove, patch{"remove", fmt.Sprintf("%s/%d", path, j), nil})
		}
	}
	next := i.reportEnv()
	if slices.EqualFunc(current, next, func(a, b core.EnvVar) bool { return reflect.DeepEqual(a, b) }) {
		return nil
	}
	slices.Reverse(remove)
	for _, v := range next {
		remove = append(remove, patch{"add", path + "/-", v})
	}
	if len(next) > 0 && annotations[reportAnnotation] != "v1" {
		annotations[reportAnnotation] = "v1"
		if existing {
			remove = append(remove, patch{"add", "/spec/template/metadata/annotations/dubbo.apache.org~1injected-metadata", "v1"})
		}
	}
	return remove
}

func availableSource(source string, nacos, zookeeper bool) bool {
	switch istio.RegistryFor(source) {
	case istio.SourceNacos:
		return nacos
	case istio.SourceZooKeeper:
		return zookeeper
	default:
		return source == istio.SourceKubernetes
	}
}

type patch struct {
	Op    string `json:"op"`
	Path  string `json:"path"`
	Value any    `json:"value"`
}

// The webhook changes the Deployment template, not the Pod. Istio sees the
// grpc-agent selection before Pod admission, independent of webhook ordering.
func (i Injector) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var review admission.AdmissionReview
	if r.Method != http.MethodPost || json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20)).Decode(&review) != nil || review.Request == nil {
		http.Error(w, "invalid admission review", http.StatusBadRequest)
		return
	}
	req := review.Request
	reply := &admission.AdmissionResponse{UID: req.UID, Allowed: true}
	if req.Namespace != i.Namespace || req.Resource.Group != "apps" || req.Resource.Resource != "deployments" || req.SubResource != "" ||
		(req.Operation != admission.Create && req.Operation != admission.Update) {
		reply.Allowed = false
		reply.Result = &metav1.Status{Message: "unexpected admission scope"}
	} else {
		var dep apps.Deployment
		err := json.Unmarshal(req.Object.Raw, &dep)
		if err == nil {
			var ops []patch
			ops, err = i.mutate(&dep)
			if err == nil && len(ops) > 0 {
				reply.PatchType = ptr.To(admission.PatchTypeJSONPatch)
				reply.Patch, err = json.Marshal(ops)
			}
		}
		if err != nil {
			reply.Allowed = false
			reply.Result = &metav1.Status{Message: err.Error()}
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(admission.AdmissionReview{TypeMeta: metav1.TypeMeta{Kind: "AdmissionReview", APIVersion: "admission.k8s.io/v1"}, Response: reply})
}

func (i Injector) mutate(dep *apps.Deployment) ([]patch, error) {
	tmpl := dep.Spec.Template
	lab, ann := tmpl.Labels, tmpl.Annotations
	if lab == nil {
		lab = map[string]string{}
	}
	if ann == nil {
		ann = map[string]string{}
	}
	spec := tmpl.Spec
	if lab[gatewayLabel] == "true" && ann[injectionTemplate] == "gateway" && spec.ServiceAccountName == "dubbo-eastwest" && dep.Name == "dubbo-eastwest" {
		return nil, nil
	}
	existing := slices.IndexFunc(spec.Containers, func(c core.Container) bool { return c.Name == workload.AgentName })
	if lab[workload.Managed] == "false" || ann[workload.Managed] == "false" || lab["sidecar.istio.io/inject"] == "false" || ann["sidecar.istio.io/inject"] == "false" {
		if existing >= 0 {
			return nil, fmt.Errorf("remove the injected template before opting out")
		}
		if lab["sidecar.istio.io/inject"] != "false" && ann["sidecar.istio.io/inject"] != "false" {
			lab["sidecar.istio.io/inject"] = "false"
			return []patch{{"add", "/spec/template/metadata/labels", lab}}, nil
		}
		return nil, nil
	}
	if spec.HostNetwork || (ann[injectionTemplate] != "" && ann[injectionTemplate] != "grpc-agent") ||
		slices.ContainsFunc(spec.Containers, func(c core.Container) bool { return c.Name == "istio-proxy" }) {
		return nil, fmt.Errorf("managed applications require grpc-agent injection and an isolated Pod network")
	}
	mainIndex := 0
	if target := ann["dubbo.apache.org/container"]; target != "" {
		mainIndex = slices.IndexFunc(spec.Containers, func(c core.Container) bool { return c.Name == target })
	} else if len(spec.Containers) != 1 && existing < 0 {
		return nil, fmt.Errorf("select the SDK container with dubbo.apache.org/container")
	}
	if mainIndex < 0 || mainIndex >= len(spec.Containers) || existing == mainIndex {
		return nil, fmt.Errorf("missing SDK container")
	}
	app := spec.Containers[mainIndex]
	name := lab[workload.Service]
	if name == "" {
		name = lab["app.kubernetes.io/name"]
	}
	if name == "" {
		name = lab["app"]
	}
	if name == "" {
		name = dep.Name
	}
	account := spec.ServiceAccountName
	if account == "" {
		account = "default"
	}
	source := lab[workload.Source]
	if source == "" {
		source = i.Source
	}
	application := ann[workload.Application]
	if application == "" {
		application = name
	}
	if len(validation.IsDNS1123Subdomain(application)) != 0 {
		return nil, fmt.Errorf("invalid Dubbo application name")
	}
	if len(validation.IsDNS1035Label(name)) != 0 || len(name) > 54 || len(validation.IsValidLabelValue(account)) != 0 ||
		!availableSource(source, i.NacosAddress != "", i.ZooKeeperAddress != "" && i.Cluster != "") {
		return nil, fmt.Errorf("invalid service name, service account or discovery source")
	}
	if existing >= 0 {
		args := spec.Containers[existing].Args
		if slices.Contains(args, "-dual") != istio.IsDual(source) || slices.Contains(args, "-nacos") != (istio.RegistryFor(source) == istio.SourceNacos) || slices.Contains(args, "-zookeeper") != (istio.RegistryFor(source) == istio.SourceZooKeeper) {
			return nil, fmt.Errorf("discovery source change requires a fresh deployment template")
		}
		if ann[managedAnnotation] != "v1" || ann[injectionTemplate] != "grpc-agent" ||
			lab[accountKey] != account || lab[workload.Managed] != "true" || !slices.ContainsFunc(app.Env, func(e core.EnvVar) bool { return e.Name == workloadSocketEnv && e.Value == workload.Socket }) {
			return nil, fmt.Errorf("conflicting or incomplete agent injection")
		}
		// Refresh only platform-owned fields when the application next rolls out.
		// Preserve server defaults and user changes outside the injected agent.
		var updates []patch
		path := fmt.Sprintf("/spec/template/spec/containers/%d", existing)
		agent := spec.Containers[existing]
		if agent.Image != i.Image {
			updates = append(updates, patch{"replace", path + "/image", i.Image})
		}
		// Upgrade sidecars injected before the agent had its own executable.
		if len(args) > 0 && args[0] == "agent" {
			updates = append(updates, patch{"replace", path + "/args", args[1:]})
		}
		if probe := agent.ReadinessProbe; probe != nil && probe.Exec != nil &&
			slices.Equal(probe.Exec.Command, []string{"/dubbo-controller", "ready"}) {
			updates = append(updates, patch{"replace", path + "/readinessProbe/exec/command/0", "/dubbo-agent"})
		}
		if agent.SecurityContext != nil && ptr.Deref(agent.SecurityContext.RunAsUser, 0) == 1338 {
			updates = append(updates, patch{"replace", path + "/securityContext/runAsUser", int64(65532)})
		}
		// Update the fallback before report patches can shift env indices.
		// An older template has a socket but no name fallback.
		nameIndex := slices.IndexFunc(app.Env, func(e core.EnvVar) bool { return e.Name == workloadNameEnv })
		namePath := fmt.Sprintf("/spec/template/spec/containers/%d/env", mainIndex)
		if nameIndex < 0 {
			updates = append(updates, patch{"add", namePath + "/-", core.EnvVar{Name: workloadNameEnv, Value: application}})
		} else if v := app.Env[nameIndex]; v.ValueFrom == nil && v.Value != application {
			updates = append(updates, patch{"replace", fmt.Sprintf("%s/%d", namePath, nameIndex), core.EnvVar{Name: workloadNameEnv, Value: application}})
		}
		return append(updates, i.reportPatches(app, mainIndex, ann, true)...), nil
	}
	if slices.ContainsFunc(app.Env, func(e core.EnvVar) bool {
		return e.Name == workloadSocketEnv || e.Name == workloadNameEnv || e.Name == "GRPC_XDS_BOOTSTRAP" || e.Name == "GRPC_XDS_BOOTSTRAP_CONFIG"
	}) ||
		slices.ContainsFunc(app.VolumeMounts, func(m core.VolumeMount) bool { return m.MountPath == agentDir }) ||
		slices.ContainsFunc(spec.Volumes, func(v core.Volume) bool { return v.Name == "dubbo-socket" || v.Name == "dubbo-identity" }) {
		return nil, fmt.Errorf("conflicting workload configuration")
	}
	lab[workload.Managed] = "true"
	lab[workload.Service] = name
	lab[workload.Source] = source
	lab[accountKey] = account
	lab["sidecar.istio.io/inject"] = "true"
	lab["security.istio.io/tlsMode"] = "istio"
	ann[injectionTemplate] = "grpc-agent"
	if ann["proxy.istio.io/config"] == "" {
		ann["proxy.istio.io/config"] = `{"holdApplicationUntilProxyStarts":true}`
	}
	ann[managedAnnotation] = "v1"
	socket := core.Volume{Name: "dubbo-socket", VolumeSource: core.VolumeSource{EmptyDir: &core.EmptyDirVolumeSource{Medium: core.StorageMediumMemory}}}
	identity := core.Volume{Name: "dubbo-identity", VolumeSource: core.VolumeSource{Projected: &core.ProjectedVolumeSource{
		Sources: []core.VolumeProjection{
			{ServiceAccountToken: &core.ServiceAccountTokenProjection{Audience: workload.Audience, ExpirationSeconds: ptr.To(int64(600)), Path: "token"}},
			{ConfigMap: &core.ConfigMapProjection{LocalObjectReference: core.LocalObjectReference{Name: controllerCA}, Items: []core.KeyToPath{{Key: "ca.crt", Path: "ca.crt"}}}},
		},
	}}}
	agent := core.Container{Name: workload.AgentName, Image: i.Image, Args: []string{"-endpoint", i.Endpoint, "-token", identityDir + "/token", "-ca", identityDir + "/ca.crt"},
		SecurityContext: &core.SecurityContext{RunAsNonRoot: ptr.To(true), RunAsUser: ptr.To(int64(65532)), AllowPrivilegeEscalation: ptr.To(false), Capabilities: &core.Capabilities{Drop: []core.Capability{"ALL"}}},
		VolumeMounts:    []core.VolumeMount{{Name: socket.Name, MountPath: agentDir}, {Name: identity.Name, MountPath: identityDir, ReadOnly: true}},
		Resources:       core.ResourceRequirements{Requests: core.ResourceList{core.ResourceCPU: resource.MustParse("25m"), core.ResourceMemory: resource.MustParse("48Mi")}},
		ReadinessProbe:  &core.Probe{ProbeHandler: core.ProbeHandler{Exec: &core.ExecAction{Command: []string{"/dubbo-agent", "ready"}}}, PeriodSeconds: 3, FailureThreshold: 2},
	}
	if registry := istio.RegistryFor(source); registry != "" {
		if istio.IsDual(source) {
			agent.Args = append(agent.Args, "-dual")
		}
		var secret, prefix string
		if registry == istio.SourceZooKeeper {
			agent.Args = append(agent.Args, "-zookeeper", i.ZooKeeperAddress, "-cluster", i.Cluster, "-namespace", i.Namespace)
			secret, prefix = i.ZooKeeperSecret, "ZOOKEEPER"
			if secret != "" {
				agent.Args = append(agent.Args, "-zookeeper-secret", secret)
			}
		} else {
			agent.Args = append(agent.Args, "-nacos", i.NacosAddress, "-nacos-group", i.NacosGroup, "-nacos-namespace", i.NacosNamespace)
			secret, prefix = i.NacosSecret, "NACOS"
		}
		for _, item := range []struct{ name, field string }{{"POD_UID", "metadata.uid"}, {"POD_IP", "status.podIP"}} {
			agent.Env = append(agent.Env, core.EnvVar{Name: item.name, ValueFrom: &core.EnvVarSource{FieldRef: &core.ObjectFieldSelector{FieldPath: item.field}}})
		}
		if secret != "" {
			for _, key := range []string{prefix + "_USERNAME", prefix + "_PASSWORD"} {
				agent.Env = append(agent.Env, core.EnvVar{Name: key, ValueFrom: &core.EnvVarSource{SecretKeyRef: &core.SecretKeySelector{
					LocalObjectReference: core.LocalObjectReference{Name: secret}, Key: key}}})
			}
		}
	}
	ops := []patch{{"add", "/spec/template/metadata/labels", lab}, {"add", "/spec/template/metadata/annotations", ann}}
	// Append to arrays instead of reserializing user container specs, including fields unknown to this client version.
	appendItems := func(path string, size int, items ...any) {
		if size == 0 {
			ops = append(ops, patch{"add", path, items})
			return
		}
		for _, item := range items {
			ops = append(ops, patch{"add", path + "/-", item})
		}
	}
	if i.PullSecret != "" && !slices.ContainsFunc(spec.ImagePullSecrets, func(ref core.LocalObjectReference) bool { return ref.Name == i.PullSecret }) {
		appendItems("/spec/template/spec/imagePullSecrets", len(spec.ImagePullSecrets), core.LocalObjectReference{Name: i.PullSecret})
	}
	path := fmt.Sprintf("/spec/template/spec/containers/%d", mainIndex)
	appendItems(path+"/env", len(app.Env), core.EnvVar{Name: workloadSocketEnv, Value: workload.Socket}, core.EnvVar{Name: workloadNameEnv, Value: application})
	ops = append(ops, i.reportPatches(app, mainIndex, ann, false)...)
	appendItems(path+"/volumeMounts", len(app.VolumeMounts), core.VolumeMount{Name: socket.Name, MountPath: agentDir, ReadOnly: true})
	appendItems("/spec/template/spec/volumes", len(spec.Volumes), socket, identity)
	appendItems("/spec/template/spec/containers", len(spec.Containers), agent)
	return ops, nil
}
