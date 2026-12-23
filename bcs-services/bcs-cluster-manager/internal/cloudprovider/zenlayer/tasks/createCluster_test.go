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

package tasks

import (
	"net/netip"
	"strings"
	"testing"

	zks "github.com/zenlayer/zenlayercloud-sdk-go/zenlayercloud/zks20261201"

	proto "github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/api/clustermanager"
)

func ipv4CIDR(a, b, c, d byte, bits int) string {
	return netip.PrefixFrom(netip.AddrFrom4([4]byte{a, b, c, d}), bits).String()
}

func TestSyncCreatedClusterFromZKS(t *testing.T) {
	cls := &proto.Cluster{
		ClusterID: "BCS-K8S-30001",
		Region:    "ap-singapore-1",
	}
	serviceCIDR := ipv4CIDR(10, 96, 0, 0, 20)
	subnetCIDR := ipv4CIDR(10, 0, 1, 0, 24)
	info := &zks.ClusterInfo{
		ClusterId:            strPtr("zks-cls-789"),
		VpcId:                strPtr("vpc-auto"),
		SubnetId:             strPtr("sub-auto"),
		SecurityGroupId:      strPtr("sg-auto"),
		CurrentVersion:       strPtr("1.36.4-zenlayer.1"),
		ClusterSpec:          strPtr("STANDARD"),
		ContainerNetworkType: strPtr("VPC_NATIVE"),
		ServiceCidr:          strPtr(serviceCIDR),
		SubnetCidr:           strPtr(subnetCIDR),
	}

	syncCreatedClusterFromZKS(cls, info)

	if cls.VpcID != "vpc-auto" {
		t.Fatalf("VpcID = %q, want vpc-auto", cls.VpcID)
	}
	if cls.ClusterBasicSettings.SubnetID != "sub-auto" {
		t.Fatalf("SubnetID = %q, want sub-auto", cls.ClusterBasicSettings.SubnetID)
	}
	if cls.ClusterAdvanceSettings.ClusterConnectSetting.SecurityGroup != "sg-auto" {
		t.Fatalf("SecurityGroup = %q, want sg-auto", cls.ClusterAdvanceSettings.ClusterConnectSetting.SecurityGroup)
	}
	if cls.NetworkSettings.ServiceIPv4CIDR != serviceCIDR || cls.NetworkSettings.MaxServiceNum != 4096 {
		t.Fatalf("unexpected network settings: %+v", cls.NetworkSettings)
	}
	if cls.NetworkSettings.ClusterIPv4CIDR != subnetCIDR {
		t.Fatalf("ClusterIPv4CIDR = %q, want %s", cls.NetworkSettings.ClusterIPv4CIDR, subnetCIDR)
	}
}

func TestFormatZKSTaskFailure(t *testing.T) {
	err := formatZKSTaskFailure("task-1", &zks.TaskInfo{
		ErrorCode:    strPtr("QUOTA_EXCEEDED"),
		ErrorMessage: strPtr("insufficient VPC quota"),
		ErrorDetail:  strPtr("raw cloud detail"),
	})
	msg := err.Error()
	for _, want := range []string{"task-1", "QUOTA_EXCEEDED", "insufficient VPC quota", "raw cloud detail"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("expected %q in %q", want, msg)
		}
	}
}

func TestBuildClientToken(t *testing.T) {
	if got := buildClientToken("task-1", "cls-1"); got != "task-1" {
		t.Fatalf("got %q, want task-1", got)
	}
	if got := buildClientToken("", "cls-1"); got != "cls-1" {
		t.Fatalf("got %q, want cls-1", got)
	}
	long := strings.Repeat("a", 80)
	if got := buildClientToken(long, "cls-1"); len(got) != 64 {
		t.Fatalf("expected token truncated to 64, got len=%d", len(got))
	}
}
