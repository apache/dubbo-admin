/*
 * Licensed to the Apache Software Foundation (ASF) under one or more
 * contributor license agreements. See the NOTICE file distributed with
 * this work for additional information regarding copyright ownership.
 * The ASF licenses this file to You under the Apache License, Version 2.0
 * (the "License"); you may not use this file except in compliance with
 * the License. You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

package handler

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/gin-gonic/gin/binding"

	"github.com/apache/dubbo-admin/pkg/console/model"
	"github.com/apache/dubbo-admin/pkg/console/service"
	"github.com/apache/dubbo-admin/pkg/console/util"
)

func PreviewIstioConfiguration() gin.HandlerFunc {
	return func(c *gin.Context) {
		req := &model.IstioPreviewReq{}
		if err := c.ShouldBindWith(req, istioPreviewJSONBinding{}); err != nil {
			util.HandleArgumentError(c, err)
			return
		}
		preview, err := service.PreviewIstioConfiguration(req)
		if err != nil {
			util.HandleServiceError(c, err)
			return
		}
		c.JSON(http.StatusOK, model.NewSuccessResp(preview))
	}
}

// A misspelled or unsupported policy must not silently compile to a different
// policy. Keep strict decoding local to this endpoint; existing APIs retain their
// binding behavior.
type istioPreviewJSONBinding struct{}

func (istioPreviewJSONBinding) Name() string { return "json" }

func (istioPreviewJSONBinding) Bind(req *http.Request, obj any) error {
	decoder := json.NewDecoder(req.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(obj); err != nil {
		return err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return fmt.Errorf("request must contain one JSON object")
	}
	return binding.Validator.ValidateStruct(obj)
}
