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

package service

import (
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/duke-git/lancet/v2/convertor"
	"github.com/duke-git/lancet/v2/slice"
	"github.com/duke-git/lancet/v2/strutil"

	meshproto "github.com/apache/dubbo-admin/api/mesh/v1alpha1"
	"github.com/apache/dubbo-admin/pkg/common/bizerror"
	"github.com/apache/dubbo-admin/pkg/common/constants"
	consolectx "github.com/apache/dubbo-admin/pkg/console/context"
	"github.com/apache/dubbo-admin/pkg/console/model"
	"github.com/apache/dubbo-admin/pkg/core/audit"
	"github.com/apache/dubbo-admin/pkg/core/logger"
	"github.com/apache/dubbo-admin/pkg/core/manager"
	meshresource "github.com/apache/dubbo-admin/pkg/core/resource/apis/mesh/v1alpha1"
	coremodel "github.com/apache/dubbo-admin/pkg/core/resource/model"
	"github.com/apache/dubbo-admin/pkg/core/store/index"
)

// SearchInstanceByIp search instance by ip
func SearchInstanceByIp(ctx consolectx.Context, req *model.SearchReq) (*model.SearchPaginationResult, error) {
	pageData, err := manager.PageListByIndexes[*meshresource.InstanceResource](
		ctx.ResourceManager(),
		meshresource.InstanceKind,
		[]index.IndexCondition{
			{IndexName: index.ByMeshIndex, Value: req.Mesh, Operator: index.Equals},
			{IndexName: index.ByInstanceIpIndex, Value: req.Keywords, Operator: index.HasPrefix},
		},
		req.PageReq)
	if err != nil {
		return nil, err
	}
	if pageData.Data == nil || len(pageData.Data) == 0 {
		return &model.SearchPaginationResult{
			List: []*model.SearchInstanceResp{},
			PageInfo: coremodel.Pagination{
				Total:      0,
				PageSize:   req.PageReq.PageSize,
				PageOffset: req.PageReq.PageOffset,
			},
		}, nil
	}
	return &model.SearchPaginationResult{
		List: slice.Map(pageData.Data, func(_ int, item *meshresource.InstanceResource) *model.SearchInstanceResp {
			return model.NewSearchInstanceResp().FromInstanceResource(item, ctx.Config())
		}),
		PageInfo: pageData.Pagination,
	}, nil
}

// SearchInstanceByName search instance by name
func SearchInstanceByName(ctx consolectx.Context, req *model.SearchReq) (*model.SearchPaginationResult, error) {
	pageData, err := manager.PageListByIndexes[*meshresource.InstanceResource](
		ctx.ResourceManager(),
		meshresource.InstanceKind,
		[]index.IndexCondition{
			{IndexName: index.ByMeshIndex, Value: req.Mesh, Operator: index.Equals},
			{IndexName: index.ByInstanceNameIndex, Value: req.Keywords, Operator: index.HasPrefix},
		},
		req.PageReq)
	if err != nil {
		return nil, err
	}
	if pageData.Data == nil || len(pageData.Data) == 0 {
		return &model.SearchPaginationResult{
			List: []*model.SearchInstanceResp{},
			PageInfo: coremodel.Pagination{
				Total:      0,
				PageSize:   req.PageReq.PageSize,
				PageOffset: req.PageReq.PageOffset,
			},
		}, nil
	}
	return &model.SearchPaginationResult{
		List: slice.Map(pageData.Data, func(_ int, item *meshresource.InstanceResource) *model.SearchInstanceResp {
			return model.NewSearchInstanceResp().FromInstanceResource(item, ctx.Config())
		}),
		PageInfo: pageData.Pagination,
	}, nil
}

func SearchInstances(ctx consolectx.Context, req *model.SearchInstanceReq) (*model.SearchPaginationResult, error) {
	if strutil.IsNotBlank(req.Keywords) {
		return SearchInstanceByIp(ctx, &model.SearchReq{
			PageReq:    req.PageReq,
			SearchType: "ip",
			Keywords:   req.Keywords,
			Mesh:       req.Mesh,
		})
	}
	pageData, err := manager.PageListByIndexes[*meshresource.InstanceResource](
		ctx.ResourceManager(),
		meshresource.InstanceKind,
		[]index.IndexCondition{
			{IndexName: index.ByMeshIndex, Value: req.Mesh, Operator: index.Equals},
		},
		req.PageReq)
	if err != nil {
		logger.Errorf("Failed to search instance,req: %s, cause: %v", convertor.ToString(req), err)
		return nil, err
	}
	resp := model.NewSearchPaginationResult()
	var list []*model.SearchInstanceResp
	for _, item := range pageData.Data {
		list = append(list, model.NewSearchInstanceResp().FromInstanceResource(item, ctx.Config()))
	}
	resp.List = list
	resp.PageInfo = pageData.Pagination
	return resp, nil
}

func GetInstanceDetail(ctx consolectx.Context, req *model.InstanceDetailReq) (*model.InstanceDetailResp, error) {
	res, _, err := manager.GetByKey[*meshresource.InstanceResource](
		ctx.ResourceManager(),
		meshresource.InstanceKind,
		coremodel.BuildResourceKey(req.Mesh, req.InstanceName),
	)
	if err != nil {
		return nil, err
	}
	if res == nil {
		return nil, bizerror.New(bizerror.NotFoundError, fmt.Sprintf("instance %s not found", req.InstanceName))
	}

	resp := model.FromInstanceResource(res, ctx.Config())
	return resp, nil
}

func GetInstanceMetrics(ctx consolectx.Context, req *model.MetricsReq) ([]*model.MetricsResp, error) {
	res, _, err := manager.GetByKey[*meshresource.InstanceResource](
		ctx.ResourceManager(),
		meshresource.InstanceKind,
		coremodel.BuildResourceKey(req.Mesh, req.InstanceName),
	)
	if err != nil {
		return nil, err
	}
	instance := res.Spec
	metricsData, err := fetchMetricsData(instance.Ip, instance.QosPort)
	if err != nil {
		return nil, err
	}

	metricsResp := &model.MetricsResp{
		InstanceName: instance.Name,
		Metrics:      metricsData,
	}

	return []*model.MetricsResp{metricsResp}, nil
}

func UpdateInstanceTrafficStatus(ctx consolectx.Context, mesh string, appName string, instanceIP string, newDisabled bool) error {
	return UpdateInstanceTrafficWithAudit(ctx, mesh, appName, instanceIP, newDisabled, nil)
}

func UpdateInstanceTrafficWithAudit(ctx consolectx.Context, mesh, appName, instanceIP string, newDisabled bool, event *audit.AuditEvent) error {
	if event != nil {
		event.ErrorMessage = "traffic change failed"
	}
	ref := RuleRef{Kind: meshresource.ConditionRouteKind, Mesh: mesh, Name: appName + constants.ConditionRuleDotSuffix}
	return withRuleLock(ctx, ref, func() error {
		return setInstanceTrafficLocked(ctx, ref, appName, instanceIP, newDisabled, event)
	})
}

// Each toggle replaces the whole rule, so read the latest conditions only
// after taking the same lock as ordinary rule edits and rollbacks.
func setInstanceTrafficLocked(ctx consolectx.Context, ref RuleRef, appName, instanceIP string, newDisabled bool, event *audit.AuditEvent) error {
	rule, err := GetConditionRule(ctx, ref.Name, ref.Mesh)
	if err != nil {
		return err
	}
	disabled := trafficDisabled(rule, instanceIP)
	if event != nil {
		event.BeforeSnapshot = fmt.Sprintf(`{"trafficDisable":%t}`, disabled)
	}

	if disabled != newDisabled {
		var previous coremodel.Resource
		if rule == nil || rule.Spec == nil {
			rule = meshresource.NewConditionRouteResourceWithAttributes(ref.Name, ref.Mesh)
			rule.Spec = generateDefaultConditionV3(true, true, true, appName, constants.ScopeApplication)
			rule.Spec.Conditions = []string{disableExpression(instanceIP)}
		} else {
			previous = rule
			// The memory store may return a shared pointer. Only edit a private copy.
			rule = rule.DeepCopyObject().(*meshresource.ConditionRouteResource)
			if newDisabled {
				rule.Spec.Conditions = append(rule.Spec.Conditions, disableExpression(instanceIP))
			} else {
				rule.Spec.Conditions = slices.DeleteFunc(rule.Spec.Conditions, func(condition string) bool {
					return isInstanceTrafficDisabled(condition, instanceIP)
				})
			}
		}
		if err := meshresource.ValidateRule(rule); err != nil {
			return err
		}
		if err := persistRuleLocked(ctx, previous, rule, ""); err != nil {
			return err
		}
	}
	if event != nil {
		event.Status = audit.StatusSuccess
		event.AfterSnapshot = fmt.Sprintf(`{"trafficDisable":%t}`, trafficDisabled(rule, instanceIP))
	}
	return nil
}

func GetInstanceTrafficStatus(ctx consolectx.Context, mesh string, appName string, instanceIP string) (bool, error) {
	res, err := GetConditionRule(ctx, appName+constants.ConditionRuleDotSuffix, mesh)
	if err != nil {
		logger.Errorf("get condition rule for %s failed, cause: %s", appName, err)
		return true, err
	}
	return trafficDisabled(res, instanceIP), nil
}

func trafficDisabled(rule *meshresource.ConditionRouteResource, instanceIP string) bool {
	return rule != nil && rule.Spec != nil && slices.ContainsFunc(rule.Spec.Conditions, func(condition string) bool {
		return isInstanceTrafficDisabled(condition, instanceIP)
	})
}

func disableExpression(instanceIP string) string {
	return "=>host!=" + instanceIP
}

func generateDefaultConditionV3(Enabled, Force, Runtime bool, Key, Scope string) *meshproto.ConditionRoute {
	return &meshproto.ConditionRoute{
		ConfigVersion: constants.ConfiguratorVersionV3,
		Priority:      0,
		Enabled:       true,
		Force:         Force,
		Runtime:       Runtime,
		Key:           Key,
		Scope:         Scope,
		Conditions:    make([]string, 0),
	}
}

// isInstanceTrafficDisabled judge if a condition is instance traffic disable expression or not.
// A condition include fromCondition and toCondition which is seperated by `=>`.
// return true if the instance traffic is disabled, otherwise return false.
func isInstanceTrafficDisabled(condition string, targetIP string) bool {
	if len(condition) == 0 {
		return false
	}
	condition = strings.ReplaceAll(condition, " ", "")
	// only accept string start with `=>`
	if !strings.HasPrefix(condition, "=>") {
		return false
	}
	toCondition := strings.TrimPrefix(condition, "=>")

	if !strings.Contains(toCondition, targetIP) {
		return false
	}
	targetExpression := "host!=" + targetIP
	if targetExpression != toCondition {
		return false
	}
	return true
}

func GetInstanceAccessLogOpenStatus(ctx consolectx.Context, mesh string, applicationName string, instanceIP string) (bool, error) {
	appConfiguratorName := applicationName + constants.ConfiguratorRuleDotSuffix
	res, err := GetConfigurator(ctx, appConfiguratorName, mesh)
	if err != nil {
		logger.Errorf("get configurator for %s failed, cause: %s", appConfiguratorName, err)
		return false, err
	}
	if res == nil || res.Spec == nil {
		return false, nil
	}
	openAccessLog := false
	if res.Spec.Enabled {
		slice.ForEachWithBreak(res.Spec.Configs, func(_ int, conf *meshproto.OverrideConfig) bool {
			openAccessLog = isInstanceAccessLogOpen(conf, instanceIP)
			return openAccessLog
		})
	}
	return openAccessLog, nil
}

func UpdateInstanceAccessLogOpenStatus(
	ctx consolectx.Context,
	mesh string,
	appName string,
	instanceIP string,
	openStatus bool) error {
	appConfiguratorName := appName + constants.ConfiguratorRuleDotSuffix
	res, err := GetConfigurator(ctx, appConfiguratorName, mesh)
	if err != nil {
		logger.Errorf("get configurator for %s failed, cause: %s", appConfiguratorName, err)
		return err
	}
	// if configurator doesn't exist
	if res == nil || res.Spec == nil {
		// if user needs to disable accesslog, directly return
		if !openStatus {
			logger.Warnf("the instance %s accesslog is disabled, skip updating configurator", instanceIP)
			return nil
		}
		// otherwise create a new configurator with accesslog opened
		res = meshresource.NewDynamicConfigResourceWithAttributes(appConfiguratorName, mesh)
		res.Spec = &meshproto.DynamicConfig{
			Key:           appName,
			Scope:         constants.ScopeApplication,
			ConfigVersion: constants.ConfiguratorVersionV3,
			Enabled:       true,
			Configs: []*meshproto.OverrideConfig{
				{
					Side:          constants.SideProvider,
					Match:         &meshproto.ConditionMatch{Address: &meshproto.AddressMatch{Wildcard: instanceIP + `:*`}},
					Parameters:    map[string]string{`accesslog`: `true`},
					XGenerateByCp: true,
				},
			},
		}
		err := CreateConfigurator(ctx, res)
		if err != nil {
			logger.Errorf("create configurator for instance %s%s failed, cause: %s", appName, instanceIP, err)
			return err
		}
		return nil
	}

	// otherwise we need to match config one by one
	for i, config := range res.Spec.Configs {
		accessLogOpened := isInstanceAccessLogOpen(config, instanceIP)
		// if user needs to open accesslog and accesslog is already opened, directly return
		if openStatus && accessLogOpened {
			logger.Warnf("the instance %s accesslog is already opened, skip updating configurator", instanceIP)
			return nil
		}
		// if user needs to close accesslog and accesslog is opened, remove the config and return
		if !openStatus && accessLogOpened {
			res.Spec.Configs = slice.Concat(res.Spec.Configs[:i], res.Spec.Configs[i+1:])
			err := UpdateConfigurator(ctx, res)
			if err != nil {
				logger.Errorf("update configurator for instance %s%s failed, cause: %s", appName, instanceIP, err)
				return err
			}
			return nil
		}
	}
	// if user needs to close accesslog and accesslog is not opened, directly return
	if !openStatus {
		logger.Warnf("the instance %s accesslog is already disabled, skip updating configurator", instanceIP)
		return nil
	}
	// otherwise we need to add a new config to open accesslog
	res.Spec.Configs = append(res.Spec.Configs, &meshproto.OverrideConfig{
		Side:          constants.SideProvider,
		Match:         &meshproto.ConditionMatch{Address: &meshproto.AddressMatch{Wildcard: instanceIP + `:*`}},
		Parameters:    map[string]string{`accesslog`: `true`},
		XGenerateByCp: true,
	})
	err = UpdateConfigurator(ctx, res)
	if err != nil {
		logger.Errorf("update configurator for instance %s%s failed, cause: %s", appName, instanceIP, err)
		return err
	}
	return nil
}

func isInstanceAccessLogOpen(conf *meshproto.OverrideConfig, IP string) bool {
	if conf != nil &&
		conf.Match != nil &&
		conf.Match.Address != nil &&
		conf.Match.Address.Wildcard == IP+`:*` &&
		conf.Side == constants.SideProvider &&
		conf.Parameters != nil &&
		conf.Parameters[`accesslog`] == `true` {
		return true
	}
	return false
}
func fetchMetricsData(ip string, port int64) ([]model.Metric, error) {
	url := fmt.Sprintf("http://%s:%d/metrics", ip, port)
	response, err := http.Get(url)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()

	body, err := io.ReadAll(response.Body)
	if err != nil {
		return nil, err
	}
	metrics, err := parsePrometheusData(string(body))
	if err != nil {
		return nil, err
	}
	return metrics, nil
}

// parsePrometheusData parses Prometheus text format data and converts it to a slice of Metrics.
func parsePrometheusData(data string) ([]model.Metric, error) {
	var metrics []model.Metric
	lines := strings.Split(data, "\n")

	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		parts := strings.Split(line, " ")
		if len(parts) != 2 {
			continue
		}

		metricPart := parts[0]
		valuePart := parts[1]

		// Extract the metric name and labels
		nameAndLabels := strings.SplitN(metricPart, "{", 2)
		if len(nameAndLabels) != 2 {
			continue
		}

		name := nameAndLabels[0]
		labelsPart := strings.TrimSuffix(nameAndLabels[1], "}")

		labels := make(map[string]string)
		for _, label := range strings.Split(labelsPart, ",") {
			if label == "" {
				continue
			}
			labelParts := strings.SplitN(label, "=", 2)
			if len(labelParts) == 2 {
				labels[labelParts[0]] = strings.Trim(labelParts[1], `"`)
			}
		}

		// Parse the value
		var value float64
		fmt.Sscanf(valuePart, "%f", &value)

		metrics = append(metrics, model.Metric{
			Name:   name,
			Labels: labels,
			Value:  value,
		})
	}

	return metrics, nil
}
