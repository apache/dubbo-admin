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

.PHONY: help build build-dubbo-admin build-dubbo-cp build-dubboctl test test-router-rule-chain-e2e fmt clean lint

# Build settings for the release binaries. GOOS/GOARCH/GIT_VERSION are passed
# through from the release workflow; the defaults keep the targets usable locally.
GOOS ?= linux
GOARCH ?= amd64
GIT_VERSION ?= dev
# Version keeps the user-facing "0.7.0" form (release tags are "v0.7.0"), while
# gitTag preserves the exact tag. Local builds default to GIT_VERSION=dev, so
# both version and gitTag are "dev".
VERSION ?= $(patsubst v%,%,$(GIT_VERSION))
BUILD_DATE ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
GIT_COMMIT ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo "-")

# Inject build metadata into github.com/apache/dubbo-admin/pkg/version, matching
# the BuildInfo fields exposed there.
BUILD_LDFLAGS := \
	-X github.com/apache/dubbo-admin/pkg/version.version=$(VERSION) \
	-X github.com/apache/dubbo-admin/pkg/version.gitTag=$(GIT_VERSION) \
	-X github.com/apache/dubbo-admin/pkg/version.gitCommit=$(GIT_COMMIT) \
	-X github.com/apache/dubbo-admin/pkg/version.buildDate=$(BUILD_DATE)

BIN_DIR := bin

help:
	@echo "Available commands:"
	@echo "  build-dubbo-admin - Build the console backend into bin/dubbo-admin"
	@echo "  build-dubbo-cp     - Build the control-plane console into bin/dubbo-cp (legacy release name)"
	@echo "  build-dubboctl    - Build the legacy dubboctl release artifact (same console backend)"
	@echo "  test       - Run unit tests"
	@echo "  test-router-rule-chain-e2e - Run router-rule-chain E2E tests with Dubbo-Go v3.3.2"
	@echo "  clean      - Clean test generate files"
	@echo "  fmt        - Format code"
	@echo "  lint       - Run golangci-lint"

# build-dubbo-admin builds the console backend, the single Go binary this
# repository ships, into bin/dubbo-admin.
build-dubbo-admin:
	@mkdir -p $(BIN_DIR)
	CGO_ENABLED=0 GOOS=$(GOOS) GOARCH=$(GOARCH) \
		go build -ldflags "$(BUILD_LDFLAGS)" -o $(BIN_DIR)/dubbo-admin ./app/dubbo-admin

# build-dubbo-cp keeps the legacy release-workflow artifact name for the
# control-plane console. After the Go rewrite the former cp/ctl assemblies were
# consolidated into the single console backend; see issue #1646.
build-dubbo-cp:
	@mkdir -p $(BIN_DIR)
	CGO_ENABLED=0 GOOS=$(GOOS) GOARCH=$(GOARCH) \
		go build -ldflags "$(BUILD_LDFLAGS)" -o $(BIN_DIR)/dubbo-cp ./app/dubbo-admin

# build-dubboctl keeps the legacy release-workflow target name. The standalone
# dubboctl CLI was dropped during the Go rewrite and has no Go implementation
# yet; until the release artifact split is redesigned, this target builds the
# same console backend under the legacy dubboctl name. See issue #1646.
build-dubboctl:
	@mkdir -p $(BIN_DIR)
	CGO_ENABLED=0 GOOS=$(GOOS) GOARCH=$(GOARCH) \
		go build -ldflags "$(BUILD_LDFLAGS)" -o $(BIN_DIR)/dubboctl ./app/dubbo-admin

build: build-dubbo-admin

# Run unit tests
test: clean
	go test ./... -gcflags=-l -coverprofile=coverage.txt -covermode=atomic

# Run the RouterChain E2E suite with its independent Go 1.25 / Dubbo-Go v3.3.2 module graph.
# Set DUBBO_ADMIN_E2E_ZK_ADDR and DUBBO_ADMIN_E2E_NACOS_ADDR to exercise the real config centers.
# Both host:port (for example 127.0.0.1:2181) and complete URLs are accepted.
# Example: DUBBO_ADMIN_E2E_ZK_ADDR=127.0.0.1:2181 DUBBO_ADMIN_E2E_NACOS_ADDR=http://127.0.0.1:8848 make test-router-rule-chain-e2e
test-router-rule-chain-e2e:
	go test -modfile ./go.router-e2e.mod -mod=mod -tags=e2e -count=1 ./e2e/router-rule-chain

fmt:
	go fmt ./...

# Clean test generate files
clean:
	rm -rf coverage.txt

# Run golangci-lint
lint: install-golangci-lint
	go vet ./...
	golangci-lint run ./... --timeout=10m

install-golangci-lint:
	go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.4.0
