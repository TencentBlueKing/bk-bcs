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
	"context"
	"testing"

	zks "github.com/zenlayer/zenlayercloud-sdk-go/zenlayercloud/zks20261201"

	proto "github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/api/clustermanager"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/cloudprovider"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/common"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/options"
)

func strPtr(v string) *string { return &v }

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

func TestSyncClusterMetaFromZKS(t *testing.T) {
	cls := &proto.Cluster{
		ClusterID: "BCS-K8S-10001",
		Region:    "ap-singapore-1",
	}
	info := &zks.ClusterInfo{
		ClusterId:            strPtr("zks-cls-123"),
		RegionId:             strPtr("ap-singapore-1"),
		VpcId:                strPtr("vpc-abc"),
		CurrentVersion:       strPtr("1.30.2"),
		ClusterSpec:          strPtr("L20"),
		ServiceCidr:          strPtr("127.0.0.0/24"),
		SubnetCidr:           strPtr("127.0.1.0/24"),
		ContainerNetworkType: strPtr("VPC_NATIVE"),
		ProxyMode:            strPtr("ipvs"),
	}
	area := &proto.CloudArea{BkCloudID: 1}

	syncClusterMetaFromZKS(cls, info, area)

	if cls.SystemID != "zks-cls-123" {
		t.Fatalf("SystemID = %q, want zks-cls-123", cls.SystemID)
	}
	if cls.ManageType != common.ClusterManageTypeManaged {
		t.Fatalf("ManageType = %q, want %q", cls.ManageType, common.ClusterManageTypeManaged)
	}
	if cls.VpcID != "vpc-abc" {
		t.Fatalf("VpcID = %q, want vpc-abc", cls.VpcID)
	}
	if cls.ClusterBasicSettings.Version != "1.30.2" || cls.ClusterBasicSettings.VersionName != "1.30.2" {
		t.Fatalf("unexpected basic settings version: %+v", cls.ClusterBasicSettings)
	}
	if cls.ClusterBasicSettings.ClusterLevel != "L20" || cls.ClusterBasicSettings.Area.BkCloudID != 1 {
		t.Fatalf("unexpected basic settings: %+v", cls.ClusterBasicSettings)
	}
	if !cls.ClusterAdvanceSettings.IPVS || cls.ClusterAdvanceSettings.NetworkType != "VPC_NATIVE" {
		t.Fatalf("unexpected advance settings: %+v", cls.ClusterAdvanceSettings)
	}
	if cls.NetworkSettings.ServiceIPv4CIDR != "127.0.0.0/24" || cls.NetworkSettings.MaxServiceNum != 256 {
		t.Fatalf("unexpected network settings: %+v", cls.NetworkSettings)
	}
	if cls.NetworkSettings.ClusterIPv4CIDR != "127.0.1.0/24" {
		t.Fatalf("ClusterIPv4CIDR = %q, want 127.0.1.0/24", cls.NetworkSettings.ClusterIPv4CIDR)
	}
}

func TestBuildImportClusterTask(t *testing.T) {
	options.SetGlobalCMOptions(&options.ClusterManagerOptions{})

	taskMgrInstance := newtask()
	works := taskMgrInstance.GetAllTask()
	if _, ok := works[registerClusterKubeConfigStep.StepMethod]; !ok {
		t.Fatalf("missing task handler %s", registerClusterKubeConfigStep.StepMethod)
	}
	if _, ok := works[importClusterNodesStep.StepMethod]; !ok {
		t.Fatalf("missing task handler %s", importClusterNodesStep.StepMethod)
	}

	cls := &proto.Cluster{
		ClusterID: "BCS-K8S-10002",
		ProjectID: "proj-1",
		Provider:  cloudName,
		SystemID:  "zks-cls-456",
	}
	opt := &cloudprovider.ImportClusterOption{
		Cloud:    &proto.Cloud{CloudID: cloudName, CloudProvider: cloudName},
		Operator: "tester",
	}

	task, err := taskMgrInstance.BuildImportClusterTask(cls, opt)
	if err != nil {
		t.Fatalf("BuildImportClusterTask returned err: %v", err)
	}

	wantSteps := []string{
		registerClusterKubeConfigStep.StepMethod,
		importClusterNodesStep.StepMethod,
		cloudprovider.WatchTask,
	}
	if len(task.StepSequence) != len(wantSteps) {
		t.Fatalf("StepSequence = %v, want %v", task.StepSequence, wantSteps)
	}
	for i, stepName := range wantSteps {
		if task.StepSequence[i] != stepName {
			t.Fatalf("StepSequence[%d] = %q, want %q", i, task.StepSequence[i], stepName)
		}
		if _, ok := task.Steps[stepName]; !ok {
			t.Fatalf("missing step definition for %q", stepName)
		}
	}
	if task.CurrentStep != wantSteps[0] {
		t.Fatalf("CurrentStep = %q, want %q", task.CurrentStep, wantSteps[0])
	}
	if task.CommonParams[cloudprovider.JobTypeKey.String()] != cloudprovider.ImportClusterJob.String() {
		t.Fatalf("unexpected JobType param: %q", task.CommonParams[cloudprovider.JobTypeKey.String()])
	}
	if task.CommonParams[cloudprovider.OperatorKey.String()] != "tester" {
		t.Fatalf("unexpected Operator param: %q", task.CommonParams[cloudprovider.OperatorKey.String()])
	}

	if _, err = taskMgrInstance.BuildImportClusterTask(nil, opt); err == nil {
		t.Fatal("expected error for nil cluster")
	}
	if _, err = taskMgrInstance.BuildImportClusterTask(cls, nil); err == nil {
		t.Fatal("expected error for nil option")
	}
}

func TestValidateParameterGuards(t *testing.T) {
	v := &CloudValidateManager{}
	validAcc := &proto.Account{SecretID: "ak-1", SecretKey: "sk-1"}
	validOpt := &cloudprovider.CommonOption{Account: validAcc, Region: "ap-sg-1"}

	if err := v.ImportClusterValidate(nil, validOpt); err == nil {
		t.Fatal("expected error for nil request")
	}
	if err := v.ImportClusterValidate(&proto.ImportClusterReq{}, nil); err == nil {
		t.Fatal("expected error for nil option")
	}
	if err := v.ImportClusterValidate(&proto.ImportClusterReq{
		AccountID: "acc-1",
		Region:    "ap-sg-1",
		CloudMode: &proto.ImportCloudMode{CloudID: "zks-1", KubeConfig: "raw"},
	}, validOpt); err == nil {
		t.Fatal("expected error when kubeconfig is supplied for ZKS import")
	}
	if err := v.ImportClusterValidate(&proto.ImportClusterReq{
		AccountID: "acc-1",
		Region:    "bad region",
		CloudMode: &proto.ImportCloudMode{CloudID: "zks-1"},
	}, validOpt); err == nil {
		t.Fatal("expected error for invalid region")
	}

	if err := v.ListCloudRegionClusterValidate(nil, validAcc); err == nil {
		t.Fatal("expected error for nil list request")
	}
	if err := v.ListCloudRegionClusterValidate(&proto.ListCloudRegionClusterRequest{
		AccountID: "acc-1",
		Region:    "ap-sg-1",
	}, validAcc); err != nil {
		t.Fatalf("expected valid list request, got %v", err)
	}
}

func TestClusterAndNodeManagerContracts(t *testing.T) {
	clsMgr := &Cluster{}
	if err := clsMgr.AppendCloudNodeInfo(context.Background(), nil, nil); err != nil {
		t.Fatalf("AppendCloudNodeInfo should return nil, got %v", err)
	}
	if !clsMgr.CheckIfGetNodesFromCluster(context.Background(), nil, nil) {
		t.Fatal("CheckIfGetNodesFromCluster should return true for managed ZKS clusters")
	}
	if _, err := clsMgr.ImportCluster(nil, nil); err == nil {
		t.Fatal("expected error for nil cluster in ImportCluster")
	}
	if _, err := clsMgr.ListCluster(nil); err == nil {
		t.Fatal("expected error for nil option in ListCluster")
	}
	if _, err := clsMgr.CheckClusterEndpointStatus("zks-1", true, nil); err == nil {
		t.Fatal("expected error for nil option in CheckClusterEndpointStatus")
	}

	nm := &NodeManager{}
	if _, err := nm.GetCloudRegions(nil); err == nil {
		t.Fatal("expected error for nil option in GetCloudRegions")
	}
}
