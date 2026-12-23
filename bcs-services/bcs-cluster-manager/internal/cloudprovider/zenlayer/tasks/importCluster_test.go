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
	"errors"
	"testing"

	"github.com/Tencent/bk-bcs/bcs-common/pkg/odm/drivers"
	zks "github.com/zenlayer/zenlayercloud-sdk-go/zenlayercloud/zks20261201"

	proto "github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/api/clustermanager"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/cloudprovider/zenlayer/api"
)

func strPtr(v string) *string { return &v }

type fakeNodeStore struct {
	nodes       map[string]*proto.Node
	created     []string
	updated     []string
	getErrForIP map[string]error
}

func (f *fakeNodeStore) GetNodeByIP(_ context.Context, ip string) (*proto.Node, error) {
	if err, ok := f.getErrForIP[ip]; ok {
		return nil, err
	}
	if n, ok := f.nodes[ip]; ok {
		return n, nil
	}
	return nil, drivers.ErrTableRecordNotFound
}

func (f *fakeNodeStore) CreateNode(_ context.Context, node *proto.Node) error {
	f.nodes[node.InnerIP] = node
	f.created = append(f.created, node.InnerIP)
	return nil
}

func (f *fakeNodeStore) UpdateNode(_ context.Context, node *proto.Node) error {
	f.nodes[node.InnerIP] = node
	f.updated = append(f.updated, node.InnerIP)
	return nil
}

func TestBuildClusterNode(t *testing.T) {
	cls := &proto.Cluster{
		ClusterID: "BCS-K8S-20001",
		Region:    "ap-singapore-1",
		VpcID:     "vpc-1",
	}

	t.Run("dual stack node with instance id", func(t *testing.T) {
		node, ok := buildClusterNode(cls, &zks.NodeInfo{
			InstanceId:   strPtr("ins-1"),
			NodeId:       strPtr("node-1"),
			NodeName:     strPtr("worker-1"),
			InstanceType: strPtr("S4.MEDIUM4"),
			ZoneId:       strPtr("SIN-A"),
			IpAddresses:  []string{"not-an-ip", "127.0.0.10", "::1"},
		})
		if !ok {
			t.Fatal("expected valid node")
		}
		if node.NodeID != "ins-1" || node.InnerIP != "127.0.0.10" || node.InnerIPv6 != "::1" {
			t.Fatalf("unexpected node: %+v", node)
		}
	})

	t.Run("fallback to nodeId when instanceId empty", func(t *testing.T) {
		node, ok := buildClusterNode(cls, &zks.NodeInfo{
			NodeId:      strPtr("node-2"),
			IpAddresses: []string{"127.0.0.11"},
		})
		if !ok || node.NodeID != "node-2" {
			t.Fatalf("expected fallback nodeID node-2, got ok=%v node=%+v", ok, node)
		}
	})

	t.Run("missing ip skipped", func(t *testing.T) {
		if _, ok := buildClusterNode(cls, &zks.NodeInfo{InstanceId: strPtr("ins-3")}); ok {
			t.Fatal("expected node without IP to be skipped")
		}
	})
}

func TestImportClusterNodesToCM(t *testing.T) {
	cls := &proto.Cluster{
		ClusterID: "BCS-K8S-20001",
		Region:    "ap-singapore-1",
		VpcID:     "vpc-1",
	}
	store := &fakeNodeStore{
		nodes: map[string]*proto.Node{
			"127.0.0.2": {ClusterID: "BCS-K8S-OLD", NodeID: "ins-old", InnerIP: "127.0.0.2"},
		},
		getErrForIP: map[string]error{
			"127.0.0.3": errors.New("temporary db error"),
		},
	}

	items := []*zks.NodeInfo{
		nil,
		{
			InstanceId:  strPtr("ins-prov"),
			NodeStatus:  strPtr("PROVISIONING"),
			IpAddresses: []string{"127.0.0.99"},
		},
		{
			InstanceId:  strPtr("ins-noip"),
			NodeStatus:  strPtr(api.NodeStatusRunning),
			IpAddresses: nil,
		},
		{
			InstanceId:  strPtr("ins-1"),
			NodeName:    strPtr("worker-1"),
			NodeStatus:  strPtr(api.NodeStatusRunning),
			IpAddresses: []string{"127.0.0.1", "::1"},
		},
		{
			// Existing IP from a previous cluster/record should be updated, not abort import.
			InstanceId:  strPtr("ins-2"),
			NodeName:    strPtr("worker-2"),
			NodeStatus:  strPtr(api.NodeStatusRunning),
			IpAddresses: []string{"127.0.0.2"},
		},
		{
			// Single-node DB failure should log and continue without aborting the rest.
			InstanceId:  strPtr("ins-3"),
			NodeName:    strPtr("worker-3"),
			NodeStatus:  strPtr(api.NodeStatusRunning),
			IpAddresses: []string{"127.0.0.3"},
		},
	}

	ips, ipv6s := importClusterNodesToCM(context.Background(), store, cls, items)

	if len(ips) != 3 {
		t.Fatalf("ips = %v, want 3 entries", ips)
	}
	if len(ipv6s) != 1 || ipv6s[0] != "::1" {
		t.Fatalf("ipv6s = %v, want [::1]", ipv6s)
	}
	if len(store.created) != 1 || store.created[0] != "127.0.0.1" {
		t.Fatalf("created = %v, want [127.0.0.1]", store.created)
	}
	if len(store.updated) != 1 || store.updated[0] != "127.0.0.2" {
		t.Fatalf("updated = %v, want [127.0.0.2]", store.updated)
	}
	if store.nodes["127.0.0.2"].ClusterID != cls.ClusterID || store.nodes["127.0.0.2"].NodeID != "ins-2" {
		t.Fatalf("existing node was not updated properly: %+v", store.nodes["127.0.0.2"])
	}
}
