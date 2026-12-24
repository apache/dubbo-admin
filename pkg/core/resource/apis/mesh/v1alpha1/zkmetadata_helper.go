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

package v1alpha1

import (
	"crypto/sha256"
	"fmt"
	"unicode/utf8"

	coremodel "github.com/apache/dubbo-admin/pkg/core/resource/model"
)

// ZKMetadataName bounds mesh/name for older stores while preserving the
// timestamp prefix used to order events. Paths and service identities stay
// in the resource spec, independent of the name used for storage.
func ZKMetadataName(mesh, prefix, name string) string {
	remaining := 255 - utf8.RuneCountInString(coremodel.BuildResourceKey(mesh, prefix))
	if utf8.RuneCountInString(name) > remaining {
		sum := sha256.Sum256([]byte(name))
		// Preserve every existing key that fits. For very long mesh IDs the
		// remaining space still accommodates a 128-bit identifier.
		if remaining < len("zk:")+sha256.Size*2 {
			return prefix + fmt.Sprintf("zk:%x", sum[:16])
		}
		name = fmt.Sprintf("zk:%x", sum)
	}
	return prefix + name
}

// RegistryResourceKey maps an application or instance name to its storage key.
// The full registry name stays in the resource spec and in console responses.
func RegistryResourceKey(mesh, name string) string {
	return coremodel.BuildResourceKey(mesh, ZKMetadataName(mesh, "", name))
}

func ToZKMetadataResource(mesh, nodePath, nodeData string) *ZKMetadataResource {
	res := NewZKMetadataResourceWithAttributes(ZKMetadataName(mesh, "", nodePath), mesh)
	res.Spec.NodePath = nodePath
	res.Spec.NodeData = nodeData
	return res
}

// ZKMetadataEventObject keeps the original app/service when a registry event
// needs a shorter InvolvedObjName for the legacy SQL index.
const ZKMetadataEventObject = "dubbo.apache.org/zk-metadata-event-object"

// EventObjectIndexPrefix keeps prefix queries working across store versions.
// The old store rebuilds the index directly from InvolvedObjName on startup.
func EventObjectIndexPrefix(name string) string {
	if utf8.RuneCountInString(name) <= 255 {
		return name
	}
	return string([]rune(name)[:255])
}
