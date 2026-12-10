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

import "regexp"

var (
	// credentialPattern matches an assignment of a credential to a value.
	credentialPattern = regexp.MustCompile(`(?i)\b(pass(word|wd)?|pwd|token|secret|api[_-]?key|access[_-]?key|cookie|authorization|bearer)\b(\s*[:=]\s*)("?)([^\s"',;)}\]]+(?:\s+[A-Za-z0-9._~+/=-]{6,})?)`)
	// urlCredentialPattern matches the userinfo part of a URL.
	urlCredentialPattern = regexp.MustCompile(`(?i)\b([a-z][a-z0-9+.-]*://)([^/\s:@]+):([^/\s@]+)@`)
	// privateKeyPattern matches a PEM private key block.
	privateKeyPattern = regexp.MustCompile(`(?s)-----BEGIN [A-Z ]*PRIVATE KEY-----.*?-----END [A-Z ]*PRIVATE KEY-----`)
	// privateIPv4Pattern matches the addresses of the private ranges, which are
	// environment specific.
	privateIPv4Pattern = regexp.MustCompile(`\b(?:10\.\d{1,3}\.\d{1,3}\.\d{1,3}|172\.(?:1[6-9]|2\d|3[01])\.\d{1,3}\.\d{1,3}|192\.168\.\d{1,3}\.\d{1,3})\b`)
)

// ValidateSkillContent reports the kinds of sensitive content a skill body
// carries. It backs the startup validation: a skill is shipped knowledge and
// must not carry credentials, private keys or environment-specific
// identifiers. The result is empty when the content is clean.
func ValidateSkillContent(text string) []string {
	if text == "" {
		return nil
	}
	var kinds []string
	if privateKeyPattern.MatchString(text) {
		kinds = append(kinds, "private key")
	}
	if credentialPattern.MatchString(text) {
		kinds = append(kinds, "credential assignment")
	}
	if urlCredentialPattern.MatchString(text) {
		kinds = append(kinds, "url credential")
	}
	if privateIPv4Pattern.MatchString(text) {
		kinds = append(kinds, "private address")
	}
	return kinds
}
