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

package zenlayer

import (
	"testing"

	proto "github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/api/clustermanager"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/options"
)

func TestCloudAccountValidateGuards(t *testing.T) {
	v := &CloudValidateManager{}

	if err := v.CreateCloudAccountValidate(nil); err == nil {
		t.Fatal("expected error for nil account in CreateCloudAccountValidate")
	}
	if err := v.CreateCloudAccountValidate(&proto.Account{}); err == nil {
		t.Fatal("expected error for empty credentials in CreateCloudAccountValidate")
	}
	if err := v.ImportCloudAccountValidate(nil); err == nil {
		t.Fatal("expected error for nil account in ImportCloudAccountValidate")
	}

	options.SetGlobalCMOptions(&options.ClusterManagerOptions{})
	if err := v.ImportCloudAccountValidate(&proto.Account{
		SecretID:  "ak-1",
		SecretKey: "sk-1",
	}); err == nil {
		t.Fatal("expected error when credential encryption is disabled")
	}
}
