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

package engine

import (
	compSkill "dubbo-admin-ai/component/skill"
	"dubbo-admin-ai/runtime"
	"fmt"

	"github.com/firebase/genkit/go/ai"
	"github.com/firebase/genkit/go/genkit"
)

// The names of the skill tools. They are aliases so that the agent and the
// engine cannot disagree about which tools the skill rules refer to.
const (
	SearchSkillsTool  string = compSkill.SearchSkillsToolName
	LoadSkillTool     string = compSkill.LoadSkillToolName
	ReadSkillFileTool string = compSkill.ReadSkillFileToolName
)

// SearchSkillsInput is the input of the retrieval tool.
type SearchSkillsInput struct {
	Query string `json:"query"`
	TopK  *int   `json:"top_k,omitempty"`
}

// LoadSkillInput is the input of the tool that reads a skill body.
type LoadSkillInput struct {
	Name string `json:"name"`
}

// ReadSkillFileInput is the input of the tool that reads an attached file.
type ReadSkillFileInput struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

// skillTools serves the skill mechanism to the agent.
type skillTools struct {
	catalog     compSkill.Catalog
	defaultTopK int
}

// defineSkillTools returns the skill tools, or nothing when the mechanism is
// not enabled in the deployment.
func defineSkillTools(rt *runtime.Runtime, component *compSkill.Component) []ai.Tool {
	if component == nil {
		return nil
	}
	catalog := component.GetCatalog()
	if catalog == nil {
		return nil
	}
	defaultTopK := component.GetSpec().SearchTopK
	if defaultTopK <= 0 {
		defaultTopK = compSkill.DefaultSearchTopK
	}
	tools := &skillTools{catalog: catalog, defaultTopK: defaultTopK}
	return []ai.Tool{
		tools.searchSkills(rt),
		tools.loadSkill(rt),
		tools.readSkillFile(rt),
	}
}

// searchSkills creates the tool that finds the skills matching a symptom.
func (t *skillTools) searchSkills(rt *runtime.Runtime) ai.Tool {
	g := rt.GetGenkitRegistry()
	return genkit.DefineTool(
		g, SearchSkillsTool,
		"Find reusable troubleshooting skills for a symptom or task. Returns the name and the description of the matching skills; call load_skill to read one. Use this when a symptom may have a known diagnosis procedure, NOT for facts about the running system.",
		func(ctx *ai.ToolContext, input SearchSkillsInput) (ToolOutput, error) {
			if input.Query == "" {
				return ToolOutput{}, fmt.Errorf("query is required")
			}
			topK := t.defaultTopK
			if topK <= 0 {
				topK = compSkill.DefaultSearchTopK
			}
			if input.TopK != nil && *input.TopK > 0 {
				topK = *input.TopK
			}
			candidates := t.catalog.Search(input.Query, topK)
			return ToolOutput{
				ToolName: SearchSkillsTool,
				Result:   candidates,
				Summary:  fmt.Sprintf("%d candidate skills", len(candidates)),
			}, nil
		},
	)
}

// loadSkill creates the tool that reads the body of a skill.
func (t *skillTools) loadSkill(rt *runtime.Runtime) ai.Tool {
	g := rt.GetGenkitRegistry()
	return genkit.DefineTool(
		g, LoadSkillTool,
		"Read the full instructions of a skill. Use it after search_skills returned a candidate and before acting on it. The returned instructions describe how to investigate, not what is true about the system.",
		func(ctx *ai.ToolContext, input LoadSkillInput) (ToolOutput, error) {
			if input.Name == "" {
				return ToolOutput{}, fmt.Errorf("name is required")
			}
			skill, ok := t.catalog.Get(input.Name)
			if !ok {
				return ToolOutput{}, fmt.Errorf("skill %q not found", input.Name)
			}
			return ToolOutput{
				ToolName: LoadSkillTool,
				Result: map[string]any{
					"name":        skill.Name,
					"description": skill.Description,
					"source":      skill.Source,
					"applies_to":  skill.Meta.AppliesTo,
					"body":        skill.Body,
				},
				Summary: fmt.Sprintf("loaded skill %q", skill.Name),
			}, nil
		},
	)
}

// readSkillFile creates the tool that reads a file attached to a skill.
func (t *skillTools) readSkillFile(rt *runtime.Runtime) ai.Tool {
	g := rt.GetGenkitRegistry()
	return genkit.DefineTool(
		g, ReadSkillFileTool,
		"Read a reference file attached to a skill, for example a document the skill points at. Use it only when the loaded skill instructions name a specific file.",
		func(ctx *ai.ToolContext, input ReadSkillFileInput) (ToolOutput, error) {
			if input.Name == "" {
				return ToolOutput{}, fmt.Errorf("name is required")
			}
			if input.Path == "" {
				return ToolOutput{}, fmt.Errorf("path is required")
			}
			content, err := t.catalog.ReadFile(input.Name, input.Path)
			if err != nil {
				return ToolOutput{}, err
			}
			return ToolOutput{
				ToolName: ReadSkillFileTool,
				Result: map[string]any{
					"name":    input.Name,
					"path":    input.Path,
					"content": string(content),
				},
				Summary: fmt.Sprintf("read %s of skill %q", input.Path, input.Name),
			}, nil
		},
	)
}
