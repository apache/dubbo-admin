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
	"net"
	"regexp"
	"strings"
	"unicode"
)

var (
	// credentialPattern matches an assignment of a credential to a value. The
	// fourth group catches the token after an authentication scheme, as in
	// "Authorization: Bearer hunter2".
	credentialPattern = regexp.MustCompile(`(?i)\b(pass(word|wd)?|pwd|token|secret|api[_-]?key|access[_-]?key|cookie|authorization|bearer)\b\s*[:=]\s*["']?([^\s"',;)}\]]+)(?:\s+["']?([^\s"',;)}\]]+))?`)
	// urlCredentialPattern matches the userinfo part of a URL.
	urlCredentialPattern = regexp.MustCompile(`(?i)\b([a-z][a-z0-9+.-]*://)([^/\s:@]+):([^/\s@]+)@`)
	// privateKeyPattern matches a PEM private key block.
	privateKeyPattern = regexp.MustCompile(`(?s)-----BEGIN [A-Z ]*PRIVATE KEY-----.*?-----END [A-Z ]*PRIVATE KEY-----`)
	// privateIPv4Pattern matches the addresses of the private ranges, which are
	// environment specific.
	privateIPv4Pattern = regexp.MustCompile(`\b(?:10\.\d{1,3}\.\d{1,3}\.\d{1,3}|172\.(?:1[6-9]|2\d|3[01])\.\d{1,3}\.\d{1,3}|192\.168\.\d{1,3}\.\d{1,3})\b`)
	// placeholderPattern matches the values a skill uses in place of a real
	// credential: angle-bracket and template placeholders, variable
	// interpolation, masks, and the conventional "redacted"/"changeme" words.
	placeholderPattern = regexp.MustCompile(`(?i)^(?:\$\{[^}]*\}|\$[a-z_][a-z0-9_]*|\{\{[^}]*\}\}|<[^>]*>|x{3,}|\*{2,}|\.{3,}|redacted|change[_-]?me|placeholder|your[_-][a-z0-9_-]+|example|dummy|todo|tbd|n/?a|none|nil|null)$`)
	// authSchemePattern matches the HTTP authorization schemes that precede a
	// credential. A scheme on its own is not a secret.
	authSchemePattern = regexp.MustCompile(`(?i)^(?:bearer|basic|digest|negotiate|token|bot|oauth|saml|apikey)$`)
	// placeholderBlockPattern matches the placeholders that contain whitespace,
	// so the credential patterns would otherwise split them into several
	// tokens. They are masked with a single placeholder word before the
	// credential patterns run.
	placeholderBlockPattern = regexp.MustCompile(`(?s)\{\{.*?\}\}|<[^>\n]*>|\$\{[^}\n]*\}`)
)

// ContentPolicy configures the sensitive-content detector. The zero value is
// the strict policy: no private address range is allowed. The deployment can
// allow the ranges its own documentation legitimately mentions, for example
// the service CIDR of a Kubernetes cluster.
type ContentPolicy struct {
	// AllowedPrivateCIDRs lists the private address ranges a skill may
	// mention. A private IPv4 address inside one of these ranges is not
	// reported as a finding.
	AllowedPrivateCIDRs []*net.IPNet
}

// ValidateSkillContent reports the kinds of sensitive content text carries
// under policy. It backs the startup validation: a skill is shipped knowledge
// and must not carry credentials, private keys or environment-specific
// identifiers. The result is empty when the content is clean.
//
// The credential check is heuristic, because a skill is prose. It ignores
// values that are visibly placeholders ("<token>", "${TOKEN}", "xxx",
// "REDACTED") and non-ASCII prose, so that a document can say
// "password: <injected by the secret manager>" or explain in another language
// where a secret comes from without failing validation. Quoted or unquoted
// ASCII prose after a credential key can still be reported; the policy for
// user-level sources (see DirSource.Discover) keeps such a false positive
// from failing the whole component.
func ValidateSkillContent(text string, policy ContentPolicy) []string {
	if text == "" {
		return nil
	}
	var kinds []string
	if privateKeyPattern.MatchString(text) {
		kinds = append(kinds, "private key")
	}
	if hasCredentialAssignment(text) {
		kinds = append(kinds, "credential assignment")
	}
	if hasURLCredential(text) {
		kinds = append(kinds, "url credential")
	}
	if hasPrivateAddress(text, policy) {
		kinds = append(kinds, "private address")
	}
	return kinds
}

// hasCredentialAssignment reports whether text assigns a credential-like
// value to a credential-like key. A value after an authentication scheme is
// the one that matters: "Authorization: Bearer <token>" is a placeholder,
// while "Authorization: Bearer hunter2" is a credential.
func hasCredentialAssignment(text string) bool {
	for _, match := range credentialPattern.FindAllStringSubmatch(maskPlaceholders(text), -1) {
		value := match[3]
		if next := match[4]; next != "" && authSchemePattern.MatchString(value) {
			value = next
		}
		if looksLikeCredentialValue(value) {
			return true
		}
	}
	return false
}

// hasURLCredential reports whether a URL in text carries a credential-like
// userinfo password.
func hasURLCredential(text string) bool {
	for _, match := range urlCredentialPattern.FindAllStringSubmatch(maskPlaceholders(text), -1) {
		if looksLikeCredentialValue(match[3]) {
			return true
		}
	}
	return false
}

// maskPlaceholders replaces the placeholders that contain whitespace with a
// single word, so that the credential patterns see the whole placeholder as
// the assigned value.
func maskPlaceholders(text string) string {
	return placeholderBlockPattern.ReplaceAllString(text, " placeholder ")
}

// looksLikeCredentialValue reports whether value plausibly is credential
// material. Placeholders and non-ASCII prose are not.
func looksLikeCredentialValue(value string) bool {
	value = strings.Trim(value, `"'`)
	if value == "" || placeholderPattern.MatchString(value) {
		return false
	}
	for _, r := range value {
		if r > unicode.MaxASCII {
			// Credential material is ASCII. A non-ASCII value is prose, for
			// example a translated explanation of where to inject a secret.
			return false
		}
	}
	return true
}

// hasPrivateAddress reports whether text carries a private-range IPv4 address
// outside the policy's allowlist.
func hasPrivateAddress(text string, policy ContentPolicy) bool {
	for _, raw := range privateIPv4Pattern.FindAllString(text, -1) {
		ip := net.ParseIP(raw)
		if ip == nil {
			continue
		}
		allowed := false
		for _, network := range policy.AllowedPrivateCIDRs {
			if network != nil && network.Contains(ip) {
				allowed = true
				break
			}
		}
		if !allowed {
			return true
		}
	}
	return false
}
