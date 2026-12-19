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

package router

import (
	"github.com/gin-gonic/gin"

	consoleauth "github.com/apache/dubbo-admin/pkg/console/auth"
	consolectx "github.com/apache/dubbo-admin/pkg/console/context"
	"github.com/apache/dubbo-admin/pkg/console/handler"
	meshresource "github.com/apache/dubbo-admin/pkg/core/resource/apis/mesh/v1alpha1"
	mcpruntime "github.com/apache/dubbo-admin/pkg/mcp/runtime"
)

func InitRouter(r *gin.Engine, ctx consolectx.Context) error {
	authHandler, err := handler.NewAuthHandler(ctx)
	if err != nil {
		return err
	}
	api := r.Group("/api/v1")
	{
		auth := api.Group("/auth")
		auth.POST("/login", authHandler.Login)
		auth.GET("/providers", authHandler.Providers)
		auth.GET("/providers/:provider/login", authHandler.ProviderLogin)
		auth.GET("/providers/:provider/callback", authHandler.ProviderCallback)
	}

	protected := api.Group("")
	protected.Use(consoleauth.RequireLogin())
	protected.POST("/control-plane/istio/preview", handler.PreviewIstioConfiguration())
	if err := handler.RegisterPlatform(protected.Group("/control-plane"), ctx.Config().Platform); err != nil {
		return err
	}
	{
		auth := protected.Group("/auth")
		auth.POST("/logout", authHandler.Logout)
		auth.GET("/userinfo", authHandler.UserInfo)
	}

	registerMCPRoutes(r, protected, ctx)
	// Additional identity providers may authenticate subjects that have no
	// access to the traditional registry. Keep that authority explicit.
	protected.GET("/meshes", handler.ListMeshes(ctx))
	protected.Use(handler.TraditionalAccess(ctx.Config()))
	{
		prometheus := protected.Group("/promQL")
		prometheus.GET("/query", handler.PromQL(ctx))
	}

	{
		instance := protected.Group("/instance")
		instance.GET("/search", handler.SearchInstances(ctx))
		instance.GET("/detail", handler.GetInstanceDetail(ctx))
		{
			instanceConfig := instance.Group("/config")
			instanceConfig.GET("/trafficDisable", handler.InstanceConfigTrafficDisableGET(ctx))
			instanceConfig.PUT("/trafficDisable", handler.InstanceConfigTrafficDisablePUT(ctx))

			instanceConfig.GET("/operatorLog", handler.InstanceConfigOperatorLogGET(ctx))
			instanceConfig.PUT("/operatorLog", handler.InstanceConfigOperatorLogPUT(ctx))
		}
		instance.GET("/event", handler.GetInstanceEvents(ctx))
		instance.GET("/metric-dashboard", handler.GetGrafanaDashboard(ctx, handler.InstanceDimension, handler.MetricDashboard))
		instance.GET("/trace-dashboard", handler.GetGrafanaDashboard(ctx, handler.InstanceDimension, handler.TraceDashboard))
		instance.GET("/log-dashboard", handler.GetGrafanaDashboard(ctx, handler.InstanceDimension, handler.LogDashboard))
		instance.GET("/metrics-list", handler.GetMetricsList(ctx))
	}

	{
		application := protected.Group("/application")
		application.GET("/detail", handler.GetApplicationDetail(ctx))
		application.GET("/instance/info", handler.GetApplicationTabInstanceInfo(ctx))
		application.GET("/service/form", handler.GetApplicationServiceForm(ctx))
		application.GET("/search", handler.ApplicationSearch(ctx))
		application.GET("/graph", handler.GetApplicationGraph(ctx))
		{
			applicationConfig := application.Group("/config")
			applicationConfig.PUT("/operatorLog", handler.ApplicationConfigAccessLogPut(ctx))
			applicationConfig.GET("/operatorLog", handler.ApplicationConfigAccessLogGet(ctx))

			applicationConfig.GET("/flowWeight", handler.ApplicationConfigFlowWeightGET(ctx))
			applicationConfig.PUT("/flowWeight", handler.ApplicationConfigFlowWeightPUT(ctx))

			applicationConfig.GET("/gray", handler.ApplicationConfigGrayGET(ctx))
			applicationConfig.PUT("/gray", handler.ApplicationConfigGrayPUT(ctx))
		}
		application.GET("/event", handler.GetApplicationEvents(ctx))
		application.GET("/metric-dashboard", handler.GetGrafanaDashboard(ctx, handler.AppDimension, handler.MetricDashboard))
		application.GET("/trace-dashboard", handler.GetGrafanaDashboard(ctx, handler.AppDimension, handler.TraceDashboard))
		application.GET("/log-dashboard", handler.GetGrafanaDashboard(ctx, handler.AppDimension, handler.LogDashboard))
	}

	{
		service := protected.Group("/service")
		{
			serviceConfig := service.Group("/config")
			serviceConfig.GET("/timeout", handler.ServiceConfigTimeoutGET(ctx))
			serviceConfig.PUT("/timeout", handler.ServiceConfigTimeoutPUT(ctx))

			serviceConfig.GET("/regionPriority", handler.ServiceConfigRegionPriorityGET(ctx))
			serviceConfig.PUT("/regionPriority", handler.ServiceConfigRegionPriorityPUT(ctx))

			serviceConfig.GET("/retry", handler.ServiceConfigRetryGET(ctx))
			serviceConfig.PUT("/retry", handler.ServiceConfigRetryPUT(ctx))

			serviceConfig.GET("/argumentRoute", handler.ServiceConfigArgumentRouteGET(ctx))
			serviceConfig.PUT("/argumentRoute", handler.ServiceConfigArgumentRoutePUT(ctx))
		}
		service.GET("/metric-dashboard", handler.GetGrafanaDashboard(ctx, handler.ServiceDimension, handler.MetricDashboard))
		service.GET("/trace-dashboard", handler.GetGrafanaDashboard(ctx, handler.ServiceDimension, handler.TraceDashboard))
	}

	{
		service := protected.Group("/service")
		service.POST("/generic/invoke", handler.ServiceGenericInvoke(ctx))
		service.GET("/method/detail", handler.GetServiceMethodDetail(ctx))
		service.GET("/distribution", handler.GetServiceTabDistribution(ctx))
		service.GET("/provider-instances", handler.GetServiceProviderInstances(ctx))
		service.GET("/methods", handler.GetServiceMethodNames(ctx))
		service.GET("/search", handler.SearchServices(ctx))
		service.GET("/graph", handler.GetServiceGraph(ctx))
		service.GET("/detail", handler.GetServiceDetail(ctx))
		service.GET("/event", handler.GetServiceEvents(ctx))
		service.GET("/interfaces", handler.GetServiceInterfaces(ctx))
	}

	{
		configuration := protected.Group("/configurator")
		configuration.GET("/search", handler.ConfiguratorSearch(ctx))
		configuration.GET("/:ruleName/versions", handler.ListRuleVersions(ctx, meshresource.DynamicConfigKind))
		configuration.GET("/:ruleName/versions/:versionNo", handler.GetRuleVersion(ctx, meshresource.DynamicConfigKind))
		configuration.GET("/:ruleName/versions/:versionNo/diff", handler.DiffRuleVersion(ctx, meshresource.DynamicConfigKind))
		configuration.POST("/:ruleName/versions/:versionNo/rollback", handler.RollbackRuleVersion(ctx, meshresource.DynamicConfigKind))
		configuration.GET("/:ruleName", handler.GetConfiguratorWithRuleName(ctx))
		configuration.PUT("/:ruleName", handler.PutConfiguratorWithRuleName(ctx))
		configuration.POST("/:ruleName", handler.PostConfiguratorWithRuleName(ctx))
		configuration.DELETE("/:ruleName", handler.DeleteConfiguratorWithRuleName(ctx))
	}

	{
		conditionRule := protected.Group("/condition-rule")
		conditionRule.GET("/search", handler.ConditionRuleSearch(ctx))
		conditionRule.GET("/:ruleName/versions", handler.ListRuleVersions(ctx, meshresource.ConditionRouteKind))
		conditionRule.GET("/:ruleName/versions/:versionNo", handler.GetRuleVersion(ctx, meshresource.ConditionRouteKind))
		conditionRule.GET("/:ruleName/versions/:versionNo/diff", handler.DiffRuleVersion(ctx, meshresource.ConditionRouteKind))
		conditionRule.POST("/:ruleName/versions/:versionNo/rollback", handler.RollbackRuleVersion(ctx, meshresource.ConditionRouteKind))
		conditionRule.GET("/:ruleName", handler.GetConditionRuleWithRuleName(ctx))
		conditionRule.PUT("/:ruleName", handler.PutConditionRuleWithRuleName(ctx))
		conditionRule.POST("/:ruleName", handler.PostConditionRuleWithRuleName(ctx))
		conditionRule.DELETE("/:ruleName", handler.DeleteConditionRuleWithRuleName(ctx))
	}

	{
		tagRule := protected.Group("/tag-rule")
		tagRule.GET("/search", handler.TagRuleSearch(ctx))
		tagRule.GET("/:ruleName/versions", handler.ListRuleVersions(ctx, meshresource.TagRouteKind))
		tagRule.GET("/:ruleName/versions/:versionNo", handler.GetRuleVersion(ctx, meshresource.TagRouteKind))
		tagRule.GET("/:ruleName/versions/:versionNo/diff", handler.DiffRuleVersion(ctx, meshresource.TagRouteKind))
		tagRule.POST("/:ruleName/versions/:versionNo/rollback", handler.RollbackRuleVersion(ctx, meshresource.TagRouteKind))
		tagRule.GET("/:ruleName", handler.GetTagRuleWithRuleName(ctx))
		tagRule.PUT("/:ruleName", handler.PutTagRuleWithRuleName(ctx))
		tagRule.POST("/:ruleName", handler.PostTagRuleWithRuleName(ctx))
		tagRule.DELETE("/:ruleName", handler.DeleteTagRuleWithRuleName(ctx))
	}

	{
		affinityRule := protected.Group("/affinity-rule")
		affinityRule.GET("/search", handler.AffinityRuleSearch(ctx))
		affinityRule.GET("/:ruleName/versions", handler.ListRuleVersions(ctx, meshresource.AffinityRouteKind))
		affinityRule.GET("/:ruleName/versions/:versionNo", handler.GetRuleVersion(ctx, meshresource.AffinityRouteKind))
		affinityRule.GET("/:ruleName/versions/:versionNo/diff", handler.DiffRuleVersion(ctx, meshresource.AffinityRouteKind))
		affinityRule.POST("/:ruleName/versions/:versionNo/rollback", handler.RollbackRuleVersion(ctx, meshresource.AffinityRouteKind))
		affinityRule.GET("/:ruleName", handler.GetAffinityRuleWithRuleName(ctx))
		affinityRule.PUT("/:ruleName", handler.PutAffinityRuleWithRuleName(ctx))
		affinityRule.POST("/:ruleName", handler.PostAffinityRuleWithRuleName(ctx))
		affinityRule.DELETE("/:ruleName", handler.DeleteAffinityRuleWithRuleName(ctx))
	}

	{
		scriptRule := protected.Group("/script-rule")
		scriptRule.GET("/search", handler.ScriptRuleSearch(ctx))
		scriptRule.GET("/:ruleName/versions", handler.ListRuleVersions(ctx, meshresource.ScriptRouteKind))
		scriptRule.GET("/:ruleName/versions/:versionNo", handler.GetRuleVersion(ctx, meshresource.ScriptRouteKind))
		scriptRule.GET("/:ruleName/versions/:versionNo/diff", handler.DiffRuleVersion(ctx, meshresource.ScriptRouteKind))
		scriptRule.POST("/:ruleName/versions/:versionNo/rollback", handler.RollbackRuleVersion(ctx, meshresource.ScriptRouteKind))
		scriptRule.GET("/:ruleName", handler.GetScriptRuleWithRuleName(ctx))
		scriptRule.PUT("/:ruleName", handler.PutScriptRuleWithRuleName(ctx))
		scriptRule.POST("/:ruleName", handler.PostScriptRuleWithRuleName(ctx))
		scriptRule.DELETE("/:ruleName", handler.DeleteScriptRuleWithRuleName(ctx))
	}

	protected.GET("/prometheus", handler.GetPrometheus(ctx))
	protected.GET("/trace/start-time", handler.GetTraceStartTime(ctx))
	protected.GET("/trace/log-dashboard", handler.GetTraceLogDashboard(ctx))
	protected.GET("/search", handler.BannerGlobalSearch(ctx))
	protected.GET("/overview", handler.ClusterOverview(ctx))
	protected.GET("/metadata", handler.AdminMetadata(ctx))
	return nil
}

func registerMCPRoutes(r *gin.Engine, protected *gin.RouterGroup, ctx consolectx.Context) {
	cfg := ctx.Config()
	if cfg.MCP == nil || !cfg.MCP.Enabled {
		return
	}
	// Published tools authenticate with Server credentials or OAuth. Only
	// management operations inherit the Console session and registry rules.
	mcpruntime.RegisterRoutes(r, mcpruntime.NewHandler(ctx, cfg.MCP, mcpruntime.Options{}))

	mcp := protected.Group("/mcp/servers")
	mcp.POST("", handler.CreateMCPServer(ctx))
	mcp.Use(handler.TraditionalAccess(cfg), handler.RequireMCPMesh())
	mcp.GET("", handler.ListMCPServers(ctx))
	mcp.GET("/:serverId", handler.GetMCPServer(ctx))
	mcp.DELETE("/:serverId", handler.DeleteMCPServer(ctx))
	mcp.PUT("/:serverId/draft", handler.ReplaceMCPDraft(ctx))
	mcp.POST("/:serverId/validate", handler.ValidateMCPServer(ctx))
	mcp.POST("/:serverId/publish", handler.PublishMCPServer(ctx))
	mcp.GET("/:serverId/tools", handler.ListMCPTools(ctx))
	mcp.POST("/:serverId/tools", handler.CreateMCPTool(ctx))
	mcp.GET("/:serverId/tools/:toolId", handler.GetMCPTool(ctx))
	mcp.PUT("/:serverId/tools/:toolId", handler.UpdateMCPTool(ctx))
	mcp.DELETE("/:serverId/tools/:toolId", handler.DeleteMCPTool(ctx))
	mcp.POST("/:serverId/tools/:toolId/validate", handler.ValidateMCPTool(ctx))
	mcp.GET("/:serverId/credentials", handler.ListMCPCredentials(ctx))
	mcp.POST("/:serverId/credentials", handler.CreateMCPCredential(ctx))
	mcp.DELETE("/:serverId/credentials/:credentialId", handler.RevokeMCPCredential(ctx))
}
