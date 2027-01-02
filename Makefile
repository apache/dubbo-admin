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

.PHONY: help test test-router-rule-chain-e2e fmt clean lint build-k6

K6_VERSION ?= v1.0.0
K6_BIN ?= bin/k6-dubbo

help:
	@echo "Available commands:"
	@echo "  test       - Run unit tests"
	@echo "  test-router-rule-chain-e2e - Run router-rule-chain E2E tests with Dubbo-Go v3.3.2"
	@echo "  clean      - Clean test generate files"
	@echo "  fmt        - Format code"
	@echo "  lint       - Run golangci-lint"
	@echo "  build-k6   - Build custom k6 binary with xk6-dubbo extension into $(K6_BIN)"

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

install-xk6:
	go install go.k6.io/xk6/cmd/xk6@v1.5.1

build-k6:
	mkdir -p $(dir $(K6_BIN))
	xk6 build $(K6_VERSION) \
		--with github.com/apache/dubbo-admin/tools/xk6-dubbo=./tools/xk6-dubbo \
		--output $(K6_BIN)
