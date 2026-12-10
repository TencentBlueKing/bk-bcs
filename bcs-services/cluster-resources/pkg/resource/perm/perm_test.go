/*
 * Tencent is pleased to support the open source community by making Blueking Container Service available.
 * Copyright (C) 2019 THL A29 Limited, a Tencent company. All rights reserved.
 * Licensed under the MIT License (the "License"); you may not use this file except
 * in compliance with the License. You may obtain a copy of the License at
 * http://opensource.org/licenses/MIT
 * Unless required by applicable law or agreed to in writing, software distributed under
 * the License is distributed on an "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND,
 * either express or implied. See the License for the specific language governing permissions and
 * limitations under the License.
 */

package perm

import (
	"context"
	"testing"

	crAction "github.com/Tencent/bk-bcs/bcs-services/cluster-resources/pkg/common/action"
	"github.com/Tencent/bk-bcs/bcs-services/cluster-resources/pkg/common/ctxkey"
	"github.com/Tencent/bk-bcs/bcs-services/cluster-resources/pkg/config"
)

func TestValidateSkipsSystemCaller(t *testing.T) {
	old := config.G.Auth.Disabled
	config.G.Auth.Disabled = false
	t.Cleanup(func() { config.G.Auth.Disabled = old })

	ctx := context.WithValue(context.Background(), ctxkey.SystemCallerKey, true)
	if err := Validate(ctx, "deployments", crAction.Delete, "p1", "BCS-K8S-1", "ns1"); err != nil {
		t.Fatalf("system caller should skip iam, got %v", err)
	}
}
