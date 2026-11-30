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

// Package corpus loads the shared sensitive-data regression corpus. The same
// entries drive the text, model-input, logging, and derived-index boundary
// tests so a supported syntax form is verified at every exit.
package corpus

import (
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"sort"
	"strings"
)

//go:embed corpus
var embedded embed.FS

// Entry is one corpus input. Kind selects the structured boundary exercised in
// addition to the text rules: "text" (default), "json", "url", or "header".
// Secrets lists the literal substrings that must never survive sanitization.
type Entry struct {
	Name    string   `json:"name"`
	Kind    string   `json:"kind"`
	Input   string   `json:"input"`
	Secrets []string `json:"secrets"`
}

// EffectiveKind returns Kind, defaulting to "text".
func (e Entry) EffectiveKind() string {
	if e.Kind == "" {
		return "text"
	}
	return e.Kind
}

// Set is the loaded corpus. Sensitive entries must be redacted or rejected;
// benign entries must pass through byte-for-byte.
type Set struct {
	Sensitive []Entry
	Benign    []Entry
}

// Load reads and validates the embedded corpus.
func Load() (Set, error) {
	sensitive, err := loadEntries("corpus/sensitive")
	if err != nil {
		return Set{}, err
	}
	benign, err := loadEntries("corpus/benign")
	if err != nil {
		return Set{}, err
	}
	if err := validate(sensitive, benign); err != nil {
		return Set{}, err
	}
	return Set{Sensitive: sensitive, Benign: benign}, nil
}

// MustLoad is Load for tests.
func MustLoad() Set {
	set, err := Load()
	if err != nil {
		panic(err)
	}
	return set
}

func loadEntries(dir string) ([]Entry, error) {
	files, err := fs.ReadDir(embedded, dir)
	if err != nil {
		return nil, fmt.Errorf("read corpus directory %s: %w", dir, err)
	}
	var entries []Entry
	for _, file := range files {
		if file.IsDir() || !strings.HasSuffix(file.Name(), ".json") {
			continue
		}
		path := dir + "/" + file.Name()
		data, err := fs.ReadFile(embedded, path)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", path, err)
		}
		var parsed []Entry
		if err := json.Unmarshal(data, &parsed); err != nil {
			return nil, fmt.Errorf("parse %s: %w", path, err)
		}
		category := strings.TrimSuffix(file.Name(), ".json")
		for i := range parsed {
			parsed[i].Name = category + "/" + parsed[i].Name
		}
		entries = append(entries, parsed...)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name < entries[j].Name })
	return entries, nil
}

func validate(sensitive, benign []Entry) error {
	if len(sensitive) == 0 || len(benign) == 0 {
		return fmt.Errorf("corpus is empty: sensitive=%d benign=%d", len(sensitive), len(benign))
	}
	seen := make(map[string]struct{}, len(sensitive)+len(benign))
	var secrets []string
	for _, entry := range sensitive {
		if entry.Name == "" || entry.Input == "" {
			return fmt.Errorf("sensitive entry has an empty name or input")
		}
		if _, ok := seen[entry.Name]; ok {
			return fmt.Errorf("duplicate corpus entry %q", entry.Name)
		}
		seen[entry.Name] = struct{}{}
		switch entry.EffectiveKind() {
		case "text", "json", "url", "header":
		default:
			return fmt.Errorf("entry %q has unknown kind %q", entry.Name, entry.Kind)
		}
		if len(entry.Secrets) == 0 {
			return fmt.Errorf("sensitive entry %q declares no secrets", entry.Name)
		}
		for _, secret := range entry.Secrets {
			if secret == "" {
				return fmt.Errorf("sensitive entry %q has an empty secret", entry.Name)
			}
			if !strings.Contains(entry.Input, secret) {
				return fmt.Errorf("sensitive entry %q does not contain secret %q", entry.Name, secret)
			}
			secrets = append(secrets, secret)
		}
	}
	for _, entry := range benign {
		if entry.Name == "" || entry.Input == "" {
			return fmt.Errorf("benign entry has an empty name or input")
		}
		if _, ok := seen[entry.Name]; ok {
			return fmt.Errorf("duplicate corpus entry %q", entry.Name)
		}
		seen[entry.Name] = struct{}{}
		if entry.EffectiveKind() != "text" {
			return fmt.Errorf("benign entry %q must use the text kind", entry.Name)
		}
		if len(entry.Secrets) != 0 {
			return fmt.Errorf("benign entry %q must not declare secrets", entry.Name)
		}
		for _, secret := range secrets {
			if strings.Contains(entry.Input, secret) {
				return fmt.Errorf("benign entry %q contains secret %q", entry.Name, secret)
			}
		}
	}
	return nil
}
