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

func TestValidResourceID(t *testing.T) {
	cases := []struct {
		name string
		id   string
		want bool
	}{
		{name: "valid region", id: "ap-singapore-1", want: true},
		{name: "valid cluster id", id: "zks_cluster-01", want: true},
		{name: "empty", id: "", want: false},
		{name: "contains slash", id: "zks/cluster", want: false},
		{name: "contains space", id: "zks cluster", want: false},
		{name: "too long", id: strings.Repeat("a", 129), want: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ValidResourceID(tc.id); got != tc.want {
				t.Fatalf("ValidResourceID(%q) = %v, want %v", tc.id, got, tc.want)
			}
		})
	}
}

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

func TestCollectPages(t *testing.T) {
	intPtr := func(v int) *int { return &v }
	strPtr := func(v string) *string { return &v }

	t.Run("multi page success", func(t *testing.T) {
		got, err := collectPages(func(page, size int) ([]*string, *int, error) {
			if size != defaultPageSize {
				t.Fatalf("unexpected page size %d", size)
			}
			switch page {
			case 1:
				return []*string{strPtr("a"), strPtr("b")}, intPtr(3), nil
			case 2:
				return []*string{strPtr("c")}, intPtr(3), nil
			default:
				t.Fatalf("unexpected page %d", page)
				return nil, nil, nil
			}
		})
		if err != nil {
			t.Fatalf("collectPages returned err: %v", err)
		}
		if len(got) != 3 || *got[0] != "a" || *got[2] != "c" {
			t.Fatalf("unexpected items: %+v", got)
		}
	})

	t.Run("empty total", func(t *testing.T) {
		got, err := collectPages(func(_, _ int) ([]*string, *int, error) {
			return nil, intPtr(0), nil
		})
		if err != nil || len(got) != 0 {
			t.Fatalf("expected empty slice and nil err, got len=%d err=%v", len(got), err)
		}
	})

	t.Run("stalled empty batch", func(t *testing.T) {
		_, err := collectPages(func(_, _ int) ([]*string, *int, error) {
			return nil, intPtr(2), nil
		})
		if err == nil {
			t.Fatal("expected error on stalled empty batch")
		}
	})

	t.Run("overflow total", func(t *testing.T) {
		_, err := collectPages(func(_, _ int) ([]*string, *int, error) {
			return []*string{strPtr("a"), strPtr("b")}, intPtr(1), nil
		})
		if err == nil {
			t.Fatal("expected error when batch exceeds total")
		}
	})

	t.Run("fetch error propagates", func(t *testing.T) {
		wantErr := errors.New("upstream error")
		_, err := collectPages(func(_, _ int) ([]*string, *int, error) {
			return nil, nil, wantErr
		})
		if !errors.Is(err, wantErr) {
			t.Fatalf("expected %v, got %v", wantErr, err)
		}
	})
}

func TestParseAndValidateKubeConfig(t *testing.T) {
	//nolint:gosec // synthetic test fixture kubeconfig, not a real credential
	validTokenKubeConfig := `
apiVersion: v1
kind: Config
clusters:
- name: zks-cls-1
  cluster:
    server: https://127.0.0.1:6443
    certificate-authority-data: LS0tLS1CRUdJTiBDRVJUSUZJQ0FURS0tLS0tCg==
users:
- name: zks-admin
  user:
    token: test-bearer-token
contexts:
- name: default
  context:
    cluster: zks-cls-1
    user: zks-admin
current-context: default
`
	insecureKubeConfig := strings.Replace(
		validTokenKubeConfig,
		"certificate-authority-data: LS0tLS1CRUdJTiBDRVJUSUZJQ0FURS0tLS0tCg==",
		"insecure-skip-tls-verify: true",
		1,
	)
	httpKubeConfig := strings.Replace(validTokenKubeConfig, "https://", "http://", 1)
	execKubeConfig := `
apiVersion: v1
kind: Config
clusters:
- name: zks-cls-1
  cluster:
    server: https://127.0.0.1:6443
users:
- name: zks-admin
  user:
    exec:
      apiVersion: client.authentication.k8s.io/v1beta1
      command: /bin/sh
contexts:
- name: default
  context:
    cluster: zks-cls-1
    user: zks-admin
current-context: default
`

	cases := []struct {
		name    string
		raw     string
		wantErr bool
	}{
		{name: "valid https token kubeconfig", raw: validTokenKubeConfig, wantErr: false},
		{name: "reject insecure skip tls", raw: insecureKubeConfig, wantErr: true},
		{name: "reject plain http", raw: httpKubeConfig, wantErr: true},
		{name: "reject exec credential plugin", raw: execKubeConfig, wantErr: true},
		{name: "reject empty", raw: "", wantErr: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg, parsed, err := ParseAndValidateKubeConfig(tc.raw)
			if (err != nil) != tc.wantErr {
				t.Fatalf("ParseAndValidateKubeConfig() err = %v, wantErr %v", err, tc.wantErr)
			}
			if !tc.wantErr && (cfg == nil || parsed == nil || len(parsed.Clusters) != 1) {
				t.Fatalf("expected valid rest and parsed config, got cfg=%v parsed=%v", cfg, parsed)
			}
		})
	}
}
