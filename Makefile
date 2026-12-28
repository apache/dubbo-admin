# Licensed to the Apache Software Foundation (ASF) under one or more
# contributor license agreements.  See the NOTICE file distributed with
# this work for additional information regarding copyright ownership.
# The ASF licenses this file to You under the Apache License, Version 2.0
# (the "License"); you may not use this file except in compliance with
# the License.  You may obtain a copy of the License at
#
#     http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing, software
# distributed under the License is distributed on an "AS IS" BASIS,
# WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
# See the License for the specific language governing permissions and
# limitations under the License.

SHELL := bash
.DELETE_ON_ERROR:
.DEFAULT_GOAL := help
.SHELLFLAGS := -eu -o pipefail -c
MAKEFLAGS += --warn-undefined-variables
MAKEFLAGS += --no-builtin-rules
MAKEFLAGS += --no-print-directory

.PHONY: help test fmt clean lint

help:
	@echo "Available commands:"
	@echo "  test       - Run unit tests"
	@echo "  clean      - Clean test generate files"
	@echo "  fmt        - Format code"
	@echo "  lint       - Run golangci-lint"

# Run unit tests
# -short skips integration/e2e tests that require external services (Milvus, LLM APIs).
# Integration tests are additionally guarded by the `integration` build tag; run them
# explicitly with: (cd ai && go test -tags=integration ./...)
test: clean
	go test ./... -short -gcflags=-l -coverprofile=coverage.txt -covermode=atomic
	cd ai && go test ./... -short -gcflags=-l

# Format the root module and the nested ai module. Use gofmt directly for ai
# so files excluded by build tags (e.g. integration tests) are formatted too.
fmt:
	go fmt ./...
	cd ai && gofmt -w .

# Clean test generate files
clean:
	rm -rf coverage.txt

# Run golangci-lint
lint: install-golangci-lint
	go vet ./...
	golangci-lint run ./... --timeout=10m

install-golangci-lint:
	go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.4.0
