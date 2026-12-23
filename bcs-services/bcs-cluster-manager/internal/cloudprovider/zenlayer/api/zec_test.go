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
	"net/netip"
	"strings"
	"testing"

	proto "github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/api/clustermanager"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/cloudprovider"
)

func ipv4CIDR(a, b, c, d byte, bits int) string {
	return netip.PrefixFrom(netip.AddrFrom4([4]byte{a, b, c, d}), bits).String()
}

func TestValidateClusterName(t *testing.T) {
	cases := []struct {
		name    string
		input   string
		wantErr bool
	}{
		{name: "ascii valid", input: "prod-zks-01", wantErr: false},
		{name: "chinese valid", input: "生产集群-1", wantErr: false},
		{name: "empty", input: "", wantErr: true},
		{name: "leading hyphen", input: "-bad", wantErr: true},
		{name: "underscore invalid", input: "bad_name", wantErr: true},
		{name: "too long", input: strings.Repeat("a", 64), wantErr: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateClusterName(tc.input)
			if (err != nil) != tc.wantErr {
				t.Fatalf("ValidateClusterName(%q) err=%v, wantErr=%v", tc.input, err, tc.wantErr)
			}
		})
	}
}

func TestValidateClientToken(t *testing.T) {
	if err := ValidateClientToken(""); err != nil {
		t.Fatalf("empty token should be allowed, got %v", err)
	}
	if err := ValidateClientToken("task-123-abc"); err != nil {
		t.Fatalf("valid token rejected: %v", err)
	}
	if err := ValidateClientToken(strings.Repeat("x", 65)); err == nil {
		t.Fatal("expected error for token > 64 chars")
	}
	if err := ValidateClientToken("bad\ntoken"); err == nil {
		t.Fatal("expected error for non-printable token")
	}
}

func TestValidateServiceCIDR(t *testing.T) {
	cases := []struct {
		name    string
		cidr    string
		wantErr bool
	}{
		{name: "valid 10/16", cidr: ipv4CIDR(10, 96, 0, 0, 16), wantErr: false},
		{name: "valid 172.16/20", cidr: ipv4CIDR(172, 16, 0, 0, 20), wantErr: false},
		{name: "valid 192.168/24", cidr: ipv4CIDR(192, 168, 10, 0, 24), wantErr: false},
		{name: "valid 100.64/16", cidr: ipv4CIDR(100, 64, 0, 0, 16), wantErr: false},
		{name: "host bits set", cidr: ipv4CIDR(10, 96, 0, 1, 16), wantErr: true},
		{name: "mask too broad", cidr: ipv4CIDR(10, 0, 0, 0, 11), wantErr: true},
		{name: "mask too narrow", cidr: ipv4CIDR(10, 96, 0, 0, 29), wantErr: true},
		{name: "outside allowed ranges", cidr: ipv4CIDR(8, 8, 0, 0, 16), wantErr: true},
		{name: "ipv6 rejected", cidr: "fd00::/112", wantErr: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateServiceCIDR(tc.cidr)
			if (err != nil) != tc.wantErr {
				t.Fatalf("ValidateServiceCIDR(%q) err=%v, wantErr=%v", tc.cidr, err, tc.wantErr)
			}
		})
	}
}

func TestValidateCreateClusterNetwork(t *testing.T) {
	if err := ValidateCreateClusterNetwork("", "", nil); err != nil {
		t.Fatalf("auto network should succeed, got %v", err)
	}
	if err := ValidateCreateClusterNetwork("", "sub-1", nil); err == nil {
		t.Fatal("expected error when subnetId set without vpcId")
	}
	if err := ValidateCreateClusterNetwork("vpc-1", "", []string{"pod-1"}); err == nil {
		t.Fatal("expected error when subnetId missing with vpcId")
	}
	if err := ValidateCreateClusterNetwork("vpc-1", "sub-1", nil); err == nil {
		t.Fatal("expected error when podSubnetIds missing with vpcId")
	}
	if err := ValidateCreateClusterNetwork("vpc-1", "sub-1", []string{"p1", "p1"}); err == nil {
		t.Fatal("expected error on duplicate podSubnetIds")
	}
	if err := ValidateCreateClusterNetwork("vpc-1", "sub-1", []string{"p1", "p2", "p3", "p4", "p5", "p6"}); err == nil {
		t.Fatal("expected error on >5 podSubnetIds")
	}
	if err := ValidateCreateClusterNetwork("vpc-1", "sub-1", []string{"sub-1", "pod-2"}); err != nil {
		t.Fatalf("existing VPC valid combination failed: %v", err)
	}
}

func TestBuildCreateClusterRequest(t *testing.T) {
	t.Run("auto network with dry run", func(t *testing.T) {
		cls := &proto.Cluster{
			ClusterName: "zks-demo",
			Region:      "ap-singapore-1",
			ClusterBasicSettings: &proto.ClusterBasicSetting{
				Version:      "1.36.4-zenlayer.1",
				ClusterLevel: "STANDARD",
				ClusterTags:  map[string]string{"env": "dev"},
			},
			ClusterAdvanceSettings: &proto.ClusterAdvanceSetting{
				IPVS: true,
				ClusterConnectSetting: &proto.ClusterConnectSetting{
					IsExtranet:    true,
					SecurityGroup: "sg-1",
				},
			},
			NetworkSettings: &proto.NetworkSetting{
				ServiceIPv4CIDR: ipv4CIDR(10, 96, 0, 0, 16),
			},
			ExtraInfo: map[string]string{
				ExtraInfoNatGatewayEnabledKey: "true",
			},
		}

		req, err := BuildCreateClusterRequest(cls, "token-1", true)
		if err != nil {
			t.Fatalf("BuildCreateClusterRequest err: %v", err)
		}
		if req.VpcId != nil || req.SubnetId != nil || len(req.PodSubnetIds) != 0 {
			t.Fatalf("expected auto network fields omitted, got vpc=%v sub=%v pods=%v",
				req.VpcId, req.SubnetId, req.PodSubnetIds)
		}
		if req.DryRun == nil || !*req.DryRun {
			t.Fatal("expected DryRun=true")
		}
		if req.ProxyMode == nil || *req.ProxyMode != "ipvs" {
			t.Fatalf("expected ProxyMode=ipvs, got %v", req.ProxyMode)
		}
		if req.NatGatewayEnabled == nil || !*req.NatGatewayEnabled {
			t.Fatal("expected NatGatewayEnabled=true")
		}
		if req.EndpointPublicAccess == nil || !*req.EndpointPublicAccess {
			t.Fatal("expected EndpointPublicAccess=true")
		}
		if req.SecurityGroupId == nil || *req.SecurityGroupId != "sg-1" {
			t.Fatalf("expected SecurityGroupId=sg-1, got %v", req.SecurityGroupId)
		}
		if req.Tags == nil || len(req.Tags.Tags) != 1 {
			t.Fatalf("expected 1 tag, got %+v", req.Tags)
		}
	})

	t.Run("existing vpc network", func(t *testing.T) {
		cls := &proto.Cluster{
			ClusterName: "zks-existing-vpc",
			Region:      "ap-singapore-1",
			VpcID:       "vpc-1",
			ClusterBasicSettings: &proto.ClusterBasicSetting{
				Version:      "1.36.4-zenlayer.1",
				ClusterLevel: "STANDARD",
				SubnetID:     "sub-cls-1",
			},
			NetworkSettings: &proto.NetworkSetting{
				EniSubnetIDs: []string{"sub-pod-1", "sub-pod-2"},
			},
		}

		req, err := BuildCreateClusterRequest(cls, "token-2", false)
		if err != nil {
			t.Fatalf("BuildCreateClusterRequest err: %v", err)
		}
		if req.VpcId == nil || *req.VpcId != "vpc-1" ||
			req.SubnetId == nil || *req.SubnetId != "sub-cls-1" ||
			len(req.PodSubnetIds) != 2 {
			t.Fatalf("unexpected existing vpc fields: %+v", req)
		}
		if req.DryRun != nil {
			t.Fatal("expected DryRun omitted when false")
		}
		if req.ProxyMode != nil {
			t.Fatalf("expected ProxyMode omitted when IPVS=false, got %v", *req.ProxyMode)
		}
	})

	t.Run("invalid natGatewayEnabled", func(t *testing.T) {
		cls := &proto.Cluster{
			ClusterName: "zks-bad-nat",
			Region:      "ap-singapore-1",
			ClusterBasicSettings: &proto.ClusterBasicSetting{
				Version:      "1.36.4-zenlayer.1",
				ClusterLevel: "STANDARD",
			},
			ExtraInfo: map[string]string{ExtraInfoNatGatewayEnabledKey: "yes"},
		}
		if _, err := BuildCreateClusterRequest(cls, "", false); err == nil {
			t.Fatal("expected error for invalid natGatewayEnabled")
		}
	})
}

func TestNewZECClientValidation(t *testing.T) {
	if _, err := NewZECClient(nil); !errors.Is(err, cloudprovider.ErrCloudCredentialLost) {
		t.Fatalf("expected ErrCloudCredentialLost, got %v", err)
	}
	cli, err := NewZECClient(&cloudprovider.CommonOption{
		Account: &proto.Account{SecretID: "test-ak", SecretKey: "test-sk"},
	})
	if err != nil || cli == nil {
		t.Fatalf("expected valid ZEC client, got cli=%v err=%v", cli, err)
	}
	var nilCli *ZECClient
	if _, err = nilCli.ListVpcs(""); !errors.Is(err, cloudprovider.ErrServerIsNil) {
		t.Fatalf("expected ErrServerIsNil, got %v", err)
	}
}
