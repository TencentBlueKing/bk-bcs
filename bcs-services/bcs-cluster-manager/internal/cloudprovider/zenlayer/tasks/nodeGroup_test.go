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
	"context"
	"slices"
	"testing"

	"github.com/Tencent/bk-bcs/bcs-common/pkg/odm/drivers"
	zks "github.com/zenlayer/zenlayercloud-sdk-go/zenlayercloud/zks20261201"

	proto "github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/api/clustermanager"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/cloudprovider/zenlayer/api"
)

type memNodeStore struct {
	nodes map[string]*proto.Node
}

func (m *memNodeStore) GetNodeByIP(_ context.Context, ip string) (*proto.Node, error) {
	if n, ok := m.nodes[ip]; ok {
		return n, nil
	}
	return nil, drivers.ErrTableRecordNotFound
}

func (m *memNodeStore) CreateNode(_ context.Context, node *proto.Node) error {
	m.nodes[node.InnerIP] = node
	return nil
}

func (m *memNodeStore) UpdateNode(_ context.Context, node *proto.Node) error {
	m.nodes[node.InnerIP] = node
	return nil
}

func TestResolveZKSNodeIDsForRemoval(t *testing.T) {
	strPtr := func(v string) *string { return &v }
	cloudNodes := []*zks.NodeInfo{
		{NodeId: strPtr("znode-1"), InstanceId: strPtr("inst-1"), IpAddresses: []string{"10.0.0.1"}, NodeStatus: strPtr(api.NodeStatusRunning)},
		{NodeId: strPtr("znode-2"), InstanceId: strPtr("inst-2"), IpAddresses: []string{"10.0.0.2"}, NodeStatus: strPtr("FAILED")},
		{NodeId: strPtr("znode-3"), InstanceId: strPtr("inst-3"), IpAddresses: []string{"10.0.0.3"}, NodeStatus: strPtr("DELETING")},
		{NodeId: strPtr("znode-4"), InstanceId: strPtr("inst-4"), IpAddresses: []string{"10.0.0.4"}, NodeStatus: strPtr(api.NodeStatusRunning)},
	}

	got := resolveZKSNodeIDsForRemoval(cloudNodes, []string{"inst-1", "inst-3"}, []string{"10.0.0.2"})
	if !slices.Equal(got, []string{"znode-1", "znode-2"}) {
		t.Fatalf("resolveZKSNodeIDsForRemoval() = %v, want [znode-1 znode-2]", got)
	}
}

func TestSyncZKSNodePoolNodesToDB(t *testing.T) {
	strPtr := func(v string) *string { return &v }
	cls := &proto.Cluster{ClusterID: "BCS-K8S-30001", Region: "ap-sg-1", VpcID: "vpc-1"}
	group := &proto.NodeGroup{NodeGroupID: "BCS-NG-30001"}
	items := []*zks.NodeInfo{
		{NodeId: strPtr("znode-old"), InstanceId: strPtr("inst-old"), IpAddresses: []string{"10.0.0.10"}, NodeStatus: strPtr(api.NodeStatusRunning)},
		{NodeId: strPtr("znode-new"), InstanceId: strPtr("inst-new"), IpAddresses: []string{"10.0.0.11"}, NodeStatus: strPtr(api.NodeStatusRunning)},
		{NodeId: strPtr("znode-prov"), InstanceId: strPtr("inst-prov"), IpAddresses: []string{"10.0.0.12"}, NodeStatus: strPtr("PROVISIONING")},
	}
	exclude := decodeExistingZKSNodeKeys(encodeExistingZKSNodeKeys(items[:1]))

	store := &memNodeStore{nodes: make(map[string]*proto.Node)}
	ips, ids := syncZKSNodePoolNodesToDB(context.Background(), store, cls, group, items, exclude)
	if !slices.Equal(ips, []string{"10.0.0.11"}) || !slices.Equal(ids, []string{"inst-new"}) {
		t.Fatalf("unexpected synced ips=%v ids=%v", ips, ids)
	}
	saved := store.nodes["10.0.0.11"]
	if saved == nil || saved.NodeGroupID != "BCS-NG-30001" || saved.NodeID != "inst-new" {
		t.Fatalf("unexpected saved node: %+v", saved)
	}
}

func TestApplyDefaultOfficialWorkerImage(t *testing.T) {
	strPtr := func(v string) *string { return &v }
	intPtr := func(v int) *int { return &v }

	group := &proto.NodeGroup{
		NodeGroupID: "BCS-NG-40001",
		LaunchTemplate: &proto.LaunchConfiguration{
			SystemDisk: &proto.DataDisk{DiskType: api.DiskCategoryStandardNVMeSSD, DiskSize: "40"},
		},
		NodeTemplate: &proto.NodeTemplate{},
	}

	if err := applyDefaultOfficialWorkerImage(group, nil); err == nil {
		t.Fatal("expected error when no official worker images are available")
	}

	err := applyDefaultOfficialWorkerImage(group, []*zks.WorkerImageInfo{
		{ImageId: strPtr("img-zks-latest"), ImageName: strPtr("Ubuntu 22.04 K8s 1.31"), MinSystemDiskSize: intPtr(60)},
		{ImageId: strPtr("img-zks-older"), ImageName: strPtr("Ubuntu 22.04 K8s 1.31 old"), MinSystemDiskSize: intPtr(40)},
	})
	if err != nil {
		t.Fatalf("applyDefaultOfficialWorkerImage returned err: %v", err)
	}
	if group.NodeOS != "img-zks-latest" ||
		group.LaunchTemplate.ImageInfo.GetImageID() != "img-zks-latest" ||
		group.LaunchTemplate.ImageInfo.GetImageName() != "Ubuntu 22.04 K8s 1.31" ||
		group.NodeTemplate.Image.GetImageID() != "img-zks-latest" {
		t.Fatalf("unexpected image resolution result: %+v", group)
	}
	if group.LaunchTemplate.SystemDisk.GetDiskSize() != "60" {
		t.Fatalf("expected system disk size bumped to 60, got %q", group.LaunchTemplate.SystemDisk.GetDiskSize())
	}
}
