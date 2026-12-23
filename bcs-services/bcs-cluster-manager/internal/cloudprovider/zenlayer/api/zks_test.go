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

package api

import (
	"errors"
	"strings"
	"testing"

	zcommon "github.com/zenlayer/zenlayercloud-sdk-go/zenlayercloud/common"

	proto "github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/api/clustermanager"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/cloudprovider"
)

func TestValidateAccountCredentials(t *testing.T) {
	cases := []struct {
		name    string
		account *proto.Account
		wantErr bool
	}{
		{name: "nil account", account: nil, wantErr: true},
		{name: "empty secretID", account: &proto.Account{SecretKey: "secret"}, wantErr: true},
		{name: "empty secretKey", account: &proto.Account{SecretID: "ak_123"}, wantErr: true},
		{name: "invalid secretID chars", account: &proto.Account{SecretID: "ak 123", SecretKey: "secret"}, wantErr: true},
		{name: "valid credentials", account: &proto.Account{SecretID: "ak_123-abc", SecretKey: "s3cr!t#key"}, wantErr: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateAccountCredentials(tc.account)
			if (err != nil) != tc.wantErr {
				t.Fatalf("ValidateAccountCredentials() err = %v, wantErr %v", err, tc.wantErr)
			}
		})
	}
}

func TestNewZKSClientValidation(t *testing.T) {
	if _, err := NewZKSClient(nil); !errors.Is(err, cloudprovider.ErrCloudCredentialLost) {
		t.Fatalf("expected ErrCloudCredentialLost for nil opt, got %v", err)
	}
	if _, err := NewZKSClient(&cloudprovider.CommonOption{}); !errors.Is(err, cloudprovider.ErrCloudCredentialLost) {
		t.Fatalf("expected ErrCloudCredentialLost for nil account, got %v", err)
	}
	cli, err := NewZKSClient(&cloudprovider.CommonOption{
		Account: &proto.Account{SecretID: "test-ak", SecretKey: "test-sk"},
		CommonConf: cloudprovider.CloudConf{
			CloudInternalEnable: true,
			CloudDomain:         "internal.zenlayer.local",
		},
	})
	if err != nil || cli == nil {
		t.Fatalf("expected valid client, got cli=%v err=%v", cli, err)
	}

	var nilCli *ZKSClient
	if err = nilCli.CheckServiceStatus(); !errors.Is(err, cloudprovider.ErrServerIsNil) {
		t.Fatalf("expected ErrServerIsNil for nil client, got %v", err)
	}
}

func TestFormatZKSErr(t *testing.T) {
	sdkErr := zcommon.NewZenlayerCloudSdkError("AUTHFAILURE_SIGNATURE_FAILURE", "bad signature", "req-1")
	got := formatZKSErr(sdkErr)
	if !strings.Contains(got, "AUTHFAILURE_SIGNATURE_FAILURE") || !strings.Contains(got, "req-1") {
		t.Fatalf("unexpected formatted sdk error: %q", got)
	}

	plainErr := errors.New("network timeout")
	if got = formatZKSErr(plainErr); got != "network timeout" {
		t.Fatalf("formatZKSErr(plain) = %q, want network timeout", got)
	}
}
