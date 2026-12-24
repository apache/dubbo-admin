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
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"dubbo-admin-ai/component/agent/react"
	"dubbo-admin-ai/component/hooks"
	"dubbo-admin-ai/component/logger"
	"dubbo-admin-ai/component/memory"
	"dubbo-admin-ai/component/models"
	compRag "dubbo-admin-ai/component/rag"
	"dubbo-admin-ai/component/server"
	"dubbo-admin-ai/component/skill"
	"dubbo-admin-ai/component/tools"
	"dubbo-admin-ai/runtime"
	"dubbo-admin-ai/security"
)

// registerFactorys explicitly registers all component factories
// Registration order determines component initialization order
func registerFactorys(rt *runtime.Runtime) {
	// Core components (no dependencies)
	rt.RegisterFactory("logger", logger.LoggerFactory)
	rt.RegisterFactory("memory", memory.MemoryFactory)

	// Hook components initialize tracing before Genkit models are created.
	rt.RegisterFactory("hooks", hooks.HookFactory)

	// Model components (depend on logger)
	rt.RegisterFactory("models", models.ModelsFactory)

	// RAG components (depend on models)
	rt.RegisterFactory("rag", compRag.RAGFactory)

	// Skill components (depend on nothing, but the tools and the agent read
	// the catalog, so they must be initialized first)
	rt.RegisterFactory("skill", skill.SkillFactory)

	// Tools components (depend on models, memory, rag, skill)
	rt.RegisterFactory("tools", tools.ToolsFactory)

	// Agent components (depend on tools, rag)
	rt.RegisterFactory("agent", react.AgentFactory)

	// Server starts after the agent and stops before it, preventing new
	// interactions while the agent drains active work during shutdown.
	rt.RegisterFactory("server", server.ServerFactory)
}

func main() {
	configPath := flag.String("config", "config.yaml", "Path to the AI configuration file")
	flag.Parse()

	// Install baseline redaction before any component (or startup failure) can
	// write an unprotected log line. Do not wrap slog.Default().Handler(): it is
	// a *slog.defaultHandler that calls log.Output, while slog.SetDefault installs
	// a handlerWriter around the new handler. Reporting a startup error would then
	// re-acquire the log mutex on the same goroutine and deadlock.
	slog.SetDefault(slog.New(security.NewRedactingHandler(
		slog.NewTextHandler(os.Stderr, nil),
	)))

	rt, err := runtime.Bootstrap(*configPath, registerFactorys)
	if err != nil {
		slog.Error("Failed to initialize runtime", "error", security.SafeError(err))
		os.Exit(1)
	}
	rt.GetLogger().Info("🤖 Dubbo Admin AI Agent Server initialized successfully")

	// Wait for interrupt signal to gracefully shutdown server
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit

	fmt.Println("🛑 Shutting down server...")

	// Stop all components
	if err := stopComponents(rt); err != nil {
		slog.Warn("Error stopping components", "error", security.SafeError(err))
	}

	fmt.Println("✅ Server exited")
}

func stopComponents(rt *runtime.Runtime) error {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	done := make(chan error)

	go func() {
		done <- rt.StopAll()
	}()

	select {
	case <-ctx.Done():
		return fmt.Errorf("shutdown timeout")
	case <-done:
		return nil
	}
}
