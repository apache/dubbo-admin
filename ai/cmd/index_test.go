// Licensed to the Apache Software Foundation (ASF) under one or more
// contributor license agreements.  See the NOTICE file distributed with
// this work for additional information regarding copyright ownership.
// The ASF licenses this file to You under the Apache License, Version 2.0
// (the "License"); you may not use this file except in compliance with
// the License.  You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestValidationFailureExitsWithoutDeadlock runs the index CLI in a child
// process with a missing directory. Wrapping slog.Default().Handler() in the
// redacting handler made reporting this error re-enter the standard log mutex
// and hang.
func TestValidationFailureExitsWithoutDeadlock(t *testing.T) {
	if os.Getenv("DUBBO_AI_INDEX_VALIDATION_HELPER") == "1" {
		os.Args = []string{"index", "-dir", filepath.Join(t.TempDir(), "missing-dir")}
		main()
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestValidationFailureExitsWithoutDeadlock$")
	cmd.Env = append(os.Environ(), "DUBBO_AI_INDEX_VALIDATION_HELPER=1")
	output, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		t.Fatalf("index startup did not exit (deadlock): output=%q", output)
	}
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 1 {
		t.Fatalf("exit code = %v, want 1; output=%q", err, output)
	}
	if !strings.Contains(string(output), "Validation error") {
		t.Fatalf("validation error was not reported: output=%q", output)
	}
}
