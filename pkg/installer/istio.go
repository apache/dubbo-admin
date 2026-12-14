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
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"helm.sh/helm/v3/pkg/chart/loader"
	"helm.sh/helm/v3/pkg/chartutil"
	"helm.sh/helm/v3/pkg/engine"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/yaml"
)

// The SDK renders only architecture-independent charts. No Istio executable
// is extracted or executed, regardless of the platform running this CLI.
const archiveName = "istio-" + IstioVersion + "-osx-arm64.tar.gz"
const archiveSHA = "e4ab5c1400d6cc07eeb83978b4febc89b22627fd1778cc1db9b8036c187f1b80"
const archiveURL = "https://github.com/istio/istio/releases/download/" + IstioVersion + "/" + archiveName

func archive(ctx context.Context, path string) ([]byte, error) {
	var source io.ReadCloser
	if path == "" {
		if exe, err := os.Executable(); err == nil {
			sibling := filepath.Join(filepath.Dir(exe), archiveName)
			if _, err := os.Stat(sibling); err == nil {
				path = sibling
			}
		}
	}
	if path != "" {
		f, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		source = f
	} else {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, archiveURL, nil)
		if err != nil {
			return nil, err
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			return nil, fmt.Errorf("download Istio: %s", resp.Status)
		}
		source = resp.Body
	}
	defer source.Close()
	data, err := io.ReadAll(io.LimitReader(source, 64<<20))
	if err != nil {
		return nil, err
	}
	if fmt.Sprintf("%x", sha256.Sum256(data)) != archiveSHA {
		return nil, fmt.Errorf("Istio %s distribution SHA-256 mismatch", IstioVersion)
	}
	return data, nil
}

func renderIstio(ctx context.Context, o Options) ([]*unstructured.Unstructured, error) {
	if o.Istio.Mode == "existing" {
		return nil, nil
	}
	data, err := archive(ctx, o.Istio.Archive)
	if err != nil {
		return nil, err
	}
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	files := map[string][]*loader.BufferedFile{}
	prefix := "istio-" + IstioVersion + "/manifests/charts/"
	for {
		entry, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		if entry.Typeflag != tar.TypeReg {
			continue
		}
		for _, part := range []string{"base", "istio-control/istio-discovery"} {
			if !strings.HasPrefix(entry.Name, prefix+part+"/") {
				continue
			}
			content, err := io.ReadAll(tr)
			if err != nil {
				return nil, err
			}
			files[part] = append(files[part], &loader.BufferedFile{Name: strings.TrimPrefix(entry.Name, prefix+part+"/"), Data: content})
		}
	}
	var result []*unstructured.Unstructured
	for _, part := range []string{"base", "istio-control/istio-discovery"} {
		chart, err := loader.LoadFiles(files[part])
		if err != nil {
			return nil, err
		}
		if chart.Metadata.Version != IstioVersion {
			return nil, fmt.Errorf("Istio chart version mismatch")
		}
		settings := map[string]any{}
		if part == "base" {
			if o.Istio.Revision != "" {
				settings["defaultRevision"] = o.Istio.Revision
			}
		} else {
			settings["global"] = map[string]any{"hub": o.Istio.Hub, "tag": IstioVersion, "istioNamespace": o.Istio.Namespace, "network": o.Network, "multiCluster": map[string]any{"clusterName": o.Cluster}}
			if o.Images.PullSecret != "" {
				settings["global"].(map[string]any)["imagePullSecrets"] = []any{o.Images.PullSecret}
			}
			settings["revision"] = o.Istio.Revision
			settings["autoscaleEnabled"] = false
			settings["replicaCount"] = o.Replicas
		}
		release := chartutil.ReleaseOptions{Name: chart.Name(), Namespace: o.Istio.Namespace, IsInstall: true, Revision: 1}
		values, err := chartutil.ToRenderValues(chart, settings, release, nil)
		if err != nil {
			return nil, err
		}
		rendered, err := engine.Render(chart, values)
		if err != nil {
			return nil, err
		}
		keys := []string{}
		for k := range rendered {
			if strings.HasSuffix(k, ".yaml") {
				keys = append(keys, k)
			}
		}
		sort.Strings(keys)
		for _, k := range keys {
			dec := yaml.NewYAMLOrJSONDecoder(strings.NewReader(rendered[k]), 4096)
			for {
				obj := new(unstructured.Unstructured)
				err := dec.Decode(obj)
				if err == io.EOF {
					break
				}
				if err != nil {
					return nil, fmt.Errorf("render %s: %w", k, err)
				}
				if obj.GetKind() == "" {
					continue
				}
				if !clusterScoped(obj.GetKind()) && obj.GetNamespace() == "" {
					obj.SetNamespace(o.Istio.Namespace)
				}
				mark(obj, o, chart.Name())
				result = append(result, obj)
			}
		}
	}
	return result, nil
}
