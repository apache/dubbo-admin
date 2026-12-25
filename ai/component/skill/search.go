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

package skill

import (
	"math"
	"sort"
	"strings"
	"unicode"
)

// The retrieval stage matches a symptom against the skill metadata. Skill
// metadata is short text with strong trigger words ("Use when ..."), so a
// keyword index over it is both more predictable and more available offline
// than an embedding service would be. The scorer is a BM25-lite: the term
// frequency saturation and the document-length normalisation of BM25, without
// the parameter tuning machinery.
const (
	// bm25K1 controls how fast a repeated term stops adding to the score.
	bm25K1 = 1.2
	// bm25B controls how much the document length is taken into account.
	bm25B = 0.75
	// nameExactBoost is added when the query is exactly the skill name.
	nameExactBoost = 100.0
	// nameTokenBoost is added when every token of the name appears in the
	// query.
	nameTokenBoost = 10.0
)

// index is an in-memory inverted index over the skill metadata.
type index struct {
	docs     []indexDoc
	postings map[string][]posting
	avgLen   float64
}

// indexDoc is one indexed skill.
type indexDoc struct {
	desc   SkillDesc
	terms  map[string]int
	length int
}

// posting records that a term occurs in a document.
type posting struct {
	doc int
	tf  int
}

// newIndex builds the index over the given skills.
func newIndex(skills []Skill) *index {
	ix := &index{postings: make(map[string][]posting)}
	total := 0
	for _, s := range skills {
		doc := indexDoc{
			desc:  SkillDesc{Name: s.Name, Description: s.Description, Source: s.Source},
			terms: make(map[string]int),
		}
		for _, term := range tokenize(s.Name + " " + s.Description) {
			doc.terms[term]++
			doc.length++
		}
		total += doc.length
		docIndex := len(ix.docs)
		for term, tf := range doc.terms {
			ix.postings[term] = append(ix.postings[term], posting{doc: docIndex, tf: tf})
		}
		ix.docs = append(ix.docs, doc)
	}
	if len(ix.docs) > 0 {
		ix.avgLen = float64(total) / float64(len(ix.docs))
	}
	return ix
}

// search returns the skills that match the query, best first.
func (ix *index) search(query string, topK int) []SkillDesc {
	if ix == nil || len(ix.docs) == 0 {
		return nil
	}
	terms := tokenize(query)
	if len(terms) == 0 {
		return nil
	}
	scores := make(map[int]float64, len(ix.docs))
	seen := make(map[string]bool, len(terms))
	for _, term := range terms {
		if seen[term] {
			continue
		}
		seen[term] = true
		postings := ix.postings[term]
		if len(postings) == 0 {
			continue
		}
		// BM25 inverse document frequency.
		idf := inverseDocumentFrequency(len(ix.docs), len(postings))
		for _, p := range postings {
			doc := &ix.docs[p.doc]
			denominator := float64(p.tf) + bm25K1*(1-bm25B+bm25B*float64(doc.length)/ix.avgLen)
			scores[p.doc] += idf * float64(p.tf) * (bm25K1 + 1) / denominator
		}
	}
	for docIndex, doc := range ix.docs {
		scores[docIndex] += nameBoost(doc.desc.Name, terms, query)
	}
	type scored struct {
		desc  SkillDesc
		score float64
	}
	ranked := make([]scored, 0, len(scores))
	for docIndex, score := range scores {
		if score <= 0 {
			continue
		}
		ranked = append(ranked, scored{desc: ix.docs[docIndex].desc, score: score})
	}
	sort.Slice(ranked, func(i, j int) bool {
		if ranked[i].score != ranked[j].score {
			return ranked[i].score > ranked[j].score
		}
		return ranked[i].desc.Name < ranked[j].desc.Name
	})
	if topK > 0 && len(ranked) > topK {
		ranked = ranked[:topK]
	}
	result := make([]SkillDesc, 0, len(ranked))
	for _, r := range ranked {
		result = append(result, r.desc)
	}
	return result
}

// nameBoost rewards a skill whose name the query mentions. The name is the
// only part of a skill the retrieval stage sees besides the description, so a
// query that names the skill explicitly should always win.
func nameBoost(name string, terms []string, query string) float64 {
	if strings.EqualFold(strings.TrimSpace(query), name) {
		return nameExactBoost
	}
	nameTerms := tokenize(name)
	if len(nameTerms) == 0 {
		return 0
	}
	present := make(map[string]bool, len(terms))
	for _, term := range terms {
		present[term] = true
	}
	matched := 0
	for _, term := range nameTerms {
		if present[term] {
			matched++
		}
	}
	if matched == len(nameTerms) {
		return nameTokenBoost
	}
	return 0
}

// inverseDocumentFrequency is the BM25 idf term.
func inverseDocumentFrequency(totalDocs, docFreq int) float64 {
	return math.Log(1 + (float64(totalDocs)-float64(docFreq)+0.5)/(float64(docFreq)+0.5))
}

// tokenize splits text into search terms. Latin words and numbers stay whole;
// CJK text has no word separators, so it is indexed as overlapping character
// bigrams, which is enough to match a symptom phrase such as "解析失败".
func tokenize(text string) []string {
	var tokens []string
	var word strings.Builder
	flush := func() {
		if word.Len() > 0 {
			tokens = append(tokens, word.String())
			word.Reset()
		}
	}
	runes := []rune(strings.ToLower(text))
	for i, r := range runes {
		switch {
		case isCJK(r):
			flush()
			if i+1 < len(runes) && isCJK(runes[i+1]) {
				tokens = append(tokens, string(r)+string(runes[i+1]))
				continue
			}
			tokens = append(tokens, string(r))
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			word.WriteRune(r)
		default:
			flush()
		}
	}
	flush()
	return tokens
}

// isCJK reports whether the rune belongs to a CJK script.
func isCJK(r rune) bool {
	return unicode.Is(unicode.Han, r) ||
		unicode.Is(unicode.Hiragana, r) ||
		unicode.Is(unicode.Katakana, r) ||
		unicode.Is(unicode.Hangul, r)
}
