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

// Package api wraps Zenlayer ZKS SDK clients and API calls for cluster-manager.
package api

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/Tencent/bk-bcs/bcs-common/common/blog"
	zcommon "github.com/zenlayer/zenlayercloud-sdk-go/zenlayercloud/common"
	zks "github.com/zenlayer/zenlayercloud-sdk-go/zenlayercloud/zks20261201"
	"k8s.io/apiextensions-apiserver/pkg/client/clientset/clientset"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/rest"

	proto "github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/api/clustermanager"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/cloudprovider"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/clusterops"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/types"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/utils"
)

const (
	// ClusterStatusRunning indicates a ZKS cluster is running and ready.
	ClusterStatusRunning = "RUNNING"
	// NodeStatusRunning indicates a ZKS node has joined the cluster.
	NodeStatusRunning = "RUNNING"
	// TemporaryKubeConfigMinutes is the ZKS temporary kubeconfig duration (7 days).
	TemporaryKubeConfigMinutes = 10080

	defaultPageSize           = 100
	maxPageNum                = 1000000
	defaultHTTPTimeoutSeconds = 10
	defaultKubeConnectTimeout = 30 * time.Second
)

var (
	validIDPattern         = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)
	accessKeyIDPattern     = regexp.MustCompile(`^[A-Za-z0-9_-]{1,256}$`)
	accessKeySecretPattern = regexp.MustCompile(`^[!-~]{1,256}$`)
)

// ValidResourceID checks whether a Zenlayer region or cluster identifier matches expected format.
func ValidResourceID(id string) bool {
	return validIDPattern.MatchString(id)
}

// ValidateAccountCredentials validates the local format of Zenlayer AccessKey credentials.
func ValidateAccountCredentials(account *proto.Account) error {
	if account == nil {
		return cloudprovider.ErrCloudCredentialLost
	}
	if !accessKeyIDPattern.MatchString(account.GetSecretID()) {
		return errors.New("enter a valid Zenlayer AccessKey ID")
	}
	if !accessKeySecretPattern.MatchString(account.GetSecretKey()) {
		return errors.New("enter a valid Zenlayer AccessKey Secret")
	}
	return nil
}

// ZKSClient wraps the Zenlayer ZKS SDK client.
type ZKSClient struct {
	client *zks.Client
}

// NewZKSClient initializes a Zenlayer ZKS client from cloudprovider CommonOption.
func NewZKSClient(opt *cloudprovider.CommonOption) (*ZKSClient, error) {
	if opt == nil || opt.Account == nil {
		return nil, cloudprovider.ErrCloudCredentialLost
	}
	if err := ValidateAccountCredentials(opt.Account); err != nil {
		return nil, err
	}

	debug := false
	conf := zcommon.NewConfig().
		WithScheme(zcommon.HTTPS).
		WithTimeout(defaultHTTPTimeoutSeconds).
		WithRateLimitRetry(0, nil)
	conf.Debug = &debug
	if opt.CommonConf.CloudInternalEnable && opt.CommonConf.CloudDomain != "" {
		conf.Domain = opt.CommonConf.CloudDomain
	}

	cli, err := zks.NewClient(conf, opt.Account.SecretID, opt.Account.SecretKey)
	if err != nil {
		blog.Errorf("zenlayer NewZKSClient failed: %v", err)
		return nil, fmt.Errorf("%w: could not initialize the Zenlayer ZKS client", cloudprovider.ErrCloudInitFailed)
	}

	return &ZKSClient{client: cli}, nil
}

// CheckServiceStatus verifies that the Zenlayer AccessKey can call the ZKS service status API.
func (cli *ZKSClient) CheckServiceStatus() error {
	if cli == nil || cli.client == nil {
		return cloudprovider.ErrServerIsNil
	}

	resp, err := cli.client.DescribeKubernetesServiceStatus(zks.NewDescribeKubernetesServiceStatusRequest())
	if err != nil {
		blog.Errorf("zenlayer DescribeKubernetesServiceStatus failed: %s", formatZKSErr(err))
		var sdkErr *zcommon.ZenlayerCloudSdkError
		if errors.As(err, &sdkErr) {
			switch sdkErr.Code {
			case "AUTHFAILURE_SIGNATURE_FAILURE":
				return errors.New("zenlayer rejected the AccessKey signature, check the AccessKey ID and Secret")
			case "AUTHFAILURE_UNAUTHORIZED_OPERATION":
				return errors.New("the Zenlayer AccessKey lacks permission to query ZKS service status")
			}
		}
		return errors.New("could not verify the Zenlayer AccessKey, retry or check the Zenlayer API status")
	}
	if resp == nil || resp.Response == nil || resp.Response.Enabled == nil {
		return errors.New("zenlayer returned an incomplete ZKS service status response")
	}

	// A valid AccessKey can belong to a team that has not enabled ZKS.
	return nil
}

// ListClusterRegions queries all regions supporting ZKS clusters.
func (cli *ZKSClient) ListClusterRegions() ([]*zks.ClusterRegion, error) {
	if cli == nil || cli.client == nil {
		return nil, cloudprovider.ErrServerIsNil
	}

	resp, err := cli.client.DescribeClusterRegions(zks.NewDescribeClusterRegionsRequest())
	if err != nil {
		blog.Errorf("zenlayer DescribeClusterRegions failed: %s", formatZKSErr(err))
		return nil, fmt.Errorf("describe ZKS regions failed: %s", formatZKSErr(err))
	}
	if resp == nil || resp.Response == nil {
		return nil, cloudprovider.ErrCloudLostResponse
	}

	blog.Infof("RequestId[%s] zenlayer DescribeClusterRegions response count %d",
		utils.StringPtrToString(resp.Response.RequestId), len(resp.Response.Regions))
	return resp.Response.Regions, nil
}

// ListClusters queries all ZKS clusters in the specified region with automatic pagination.
func (cli *ZKSClient) ListClusters(region string) ([]*zks.ClusterInfo, error) {
	if cli == nil || cli.client == nil {
		return nil, cloudprovider.ErrServerIsNil
	}
	if !ValidResourceID(region) {
		return nil, fmt.Errorf("invalid ZKS region %q", region)
	}

	return collectPages(func(page, size int) ([]*zks.ClusterInfo, *int, error) {
		req := zks.NewDescribeClustersRequest()
		req.RegionIds = []string{region}
		req.PageNum = &page
		req.PageSize = &size

		resp, err := cli.client.DescribeClusters(req)
		if err != nil {
			blog.Errorf("zenlayer DescribeClusters region[%s] page[%d] failed: %s",
				region, page, formatZKSErr(err))
			return nil, nil, fmt.Errorf("describe ZKS clusters failed: %s", formatZKSErr(err))
		}
		if resp == nil || resp.Response == nil {
			return nil, nil, cloudprovider.ErrCloudLostResponse
		}

		blog.Infof("RequestId[%s] zenlayer DescribeClusters region[%s] page[%d] count[%d]",
			utils.StringPtrToString(resp.Response.RequestId), region, page, len(resp.Response.DataSet))
		return resp.Response.DataSet, resp.Response.TotalCount, nil
	})
}

// GetClusterDetail queries detailed metadata for a single ZKS cluster.
func (cli *ZKSClient) GetClusterDetail(clusterID string) (*zks.ClusterInfo, error) {
	if cli == nil || cli.client == nil {
		return nil, cloudprovider.ErrServerIsNil
	}
	if !ValidResourceID(clusterID) {
		return nil, fmt.Errorf("invalid ZKS cluster ID %q", clusterID)
	}

	req := zks.NewDescribeClusterDetailRequest()
	req.ClusterId = &clusterID

	resp, err := cli.client.DescribeClusterDetail(req)
	if err != nil {
		blog.Errorf("zenlayer DescribeClusterDetail clusterID[%s] failed: %s",
			clusterID, formatZKSErr(err))
		return nil, fmt.Errorf("describe ZKS cluster detail[%s] failed: %s", clusterID, formatZKSErr(err))
	}
	if resp == nil || resp.Response == nil || resp.Response.Cluster == nil {
		return nil, cloudprovider.ErrCloudLostResponse
	}

	info := resp.Response.Cluster
	if utils.StringPtrToString(info.ClusterId) != clusterID {
		return nil, fmt.Errorf("ZKS cluster detail mismatch: expected %s, got %s",
			clusterID, utils.StringPtrToString(info.ClusterId))
	}

	blog.Infof("RequestId[%s] zenlayer DescribeClusterDetail clusterID[%s] success",
		utils.StringPtrToString(resp.Response.RequestId), clusterID)
	return info, nil
}

// GetClusterKubeConfig retrieves a ZKS cluster kubeconfig.
// When temporary is true (used for connectivity checks), it requests a 7-day temporary credential
// instead of issuing a 3-year long-term credential on every test click.
func (cli *ZKSClient) GetClusterKubeConfig(clusterID string, isExtranet bool, temporary bool) (string, error) {
	if cli == nil || cli.client == nil {
		return "", cloudprovider.ErrServerIsNil
	}
	if !ValidResourceID(clusterID) {
		return "", fmt.Errorf("invalid ZKS cluster ID %q", clusterID)
	}

	privateIP := !isExtranet
	req := zks.NewDescribeClusterUserKubeconfigRequest()
	req.ClusterId = &clusterID
	req.PrivateIpAddress = &privateIP
	if temporary {
		minutes := TemporaryKubeConfigMinutes
		req.TemporaryDurationMinutes = &minutes
	}

	resp, err := cli.client.DescribeClusterUserKubeconfig(req)
	if err != nil {
		blog.Errorf("zenlayer DescribeClusterUserKubeconfig clusterID[%s] extranet[%v] failed: %s",
			clusterID, isExtranet, formatZKSErr(err))
		return "", fmt.Errorf("get ZKS cluster kubeconfig[%s] failed: %s", clusterID, formatZKSErr(err))
	}
	if resp == nil || resp.Response == nil || resp.Response.Kubeconfig == nil || *resp.Response.Kubeconfig == "" {
		return "", cloudprovider.ErrCloudLostResponse
	}

	blog.Infof("RequestId[%s] zenlayer DescribeClusterUserKubeconfig clusterID[%s] extranet[%v] temporary[%v] success",
		utils.StringPtrToString(resp.Response.RequestId), clusterID, isExtranet, temporary)
	return *resp.Response.Kubeconfig, nil
}

// ListClusterNodes queries all nodes in a ZKS cluster with automatic pagination.
func (cli *ZKSClient) ListClusterNodes(clusterID string) ([]*zks.NodeInfo, error) {
	if cli == nil || cli.client == nil {
		return nil, cloudprovider.ErrServerIsNil
	}
	if !ValidResourceID(clusterID) {
		return nil, fmt.Errorf("invalid ZKS cluster ID %q", clusterID)
	}

	return collectPages(func(page, size int) ([]*zks.NodeInfo, *int, error) {
		req := zks.NewDescribeClusterNodesRequest()
		req.ClusterId = &clusterID
		req.PageNum = &page
		req.PageSize = &size

		resp, err := cli.client.DescribeClusterNodes(req)
		if err != nil {
			blog.Errorf("zenlayer DescribeClusterNodes clusterID[%s] page[%d] failed: %s",
				clusterID, page, formatZKSErr(err))
			return nil, nil, fmt.Errorf("describe ZKS cluster nodes[%s] failed: %s", clusterID, formatZKSErr(err))
		}
		if resp == nil || resp.Response == nil {
			return nil, nil, cloudprovider.ErrCloudLostResponse
		}

		blog.Infof("RequestId[%s] zenlayer DescribeClusterNodes clusterID[%s] page[%d] count[%d]",
			utils.StringPtrToString(resp.Response.RequestId), clusterID, page, len(resp.Response.DataSet))
		return resp.Response.DataSet, resp.Response.TotalCount, nil
	})
}

// ParseAndValidateKubeConfig validates kubeconfig security constraints and parses it into rest and BCS configs.
func ParseAndValidateKubeConfig(raw string) (*rest.Config, *types.Config, error) {
	cfg, err := clusterops.RESTConfigFromKubeConfig([]byte(raw))
	if err != nil {
		return nil, nil, fmt.Errorf("invalid ZKS kubeconfig: %w", err)
	}
	if cfg.Insecure || !strings.HasPrefix(cfg.Host, "https://") {
		return nil, nil, errors.New("insecure or non-HTTPS ZKS kubeconfig is not allowed")
	}

	parsed, err := types.GetKubeConfigFromYAMLBody(false, types.YamlInput{YamlContent: raw})
	if err != nil {
		return nil, nil, fmt.Errorf("parse ZKS kubeconfig YAML failed: %w", err)
	}
	if len(parsed.Clusters) == 0 || len(parsed.AuthInfos) == 0 {
		return nil, nil, errors.New("ZKS kubeconfig missing cluster or user credentials")
	}

	return cfg, parsed, nil
}

// CheckClusterKubeConfig validates kubeconfig security and verifies API server connectivity and CRD read permission.
func CheckClusterKubeConfig(raw string) (*types.Config, error) {
	cfg, parsed, err := ParseAndValidateKubeConfig(raw)
	if err != nil {
		return nil, err
	}

	cfg.Timeout = defaultKubeConnectTimeout
	cs, err := clientset.NewForConfig(cfg)
	if err != nil {
		return nil, fmt.Errorf("create ZKS apiextensions client failed: %w", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), defaultKubeConnectTimeout)
	defer cancel()

	if _, err = cs.ApiextensionsV1().CustomResourceDefinitions().List(ctx, metav1.ListOptions{}); err != nil {
		return nil, fmt.Errorf("connect ZKS cluster API server failed: %w", err)
	}

	return parsed, nil
}

func collectPages[T any](fetch func(page, size int) ([]*T, *int, error)) ([]*T, error) {
	items := make([]*T, 0)
	for page := 1; page <= maxPageNum; page++ {
		batch, total, err := fetch(page, defaultPageSize)
		if err != nil {
			return nil, err
		}
		if total == nil || *total < 0 || len(items)+len(batch) > *total {
			return nil, errors.New("invalid ZKS paginated total count")
		}
		items = append(items, batch...)
		if len(items) == *total {
			return items, nil
		}
		if len(batch) == 0 {
			return nil, errors.New("incomplete ZKS paginated response")
		}
	}
	return nil, errors.New("ZKS paginated response exceeded max page limit")
}

// formatZKSErr sanitizes SDK errors into code/message/requestId without leaking credentials.
func formatZKSErr(err error) string {
	var sdkErr *zcommon.ZenlayerCloudSdkError
	if errors.As(err, &sdkErr) {
		return fmt.Sprintf("code=%s message=%s requestId=%s", sdkErr.Code, sdkErr.Message, sdkErr.RequestId)
	}
	return err.Error()
}
