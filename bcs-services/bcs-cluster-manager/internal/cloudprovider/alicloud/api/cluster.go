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
	"regexp"
	"strings"
	"time"

	cs "github.com/alibabacloud-go/cs-20151215/v8/client"
	openapi "github.com/alibabacloud-go/darabonba-openapi/v2/client"
	"github.com/alibabacloud-go/tea/tea"

	proto "github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/api/clustermanager"
)

const csEndpoint = "cs.aliyuncs.com"

var (
	regionPattern    = regexp.MustCompile(`^[a-z][a-z0-9-]{1,62}[a-z0-9]$`)
	clusterIDPattern = regexp.MustCompile(`^c[a-z0-9]{1,63}$`)
)

type clusterClient interface {
	DescribeRegions(*cs.DescribeRegionsRequest) (*cs.DescribeRegionsResponse, error)
	DescribeClustersV1(*cs.DescribeClustersV1Request) (*cs.DescribeClustersV1Response, error)
	DescribeClusterNodes(*string, *cs.DescribeClusterNodesRequest) (*cs.DescribeClusterNodesResponse, error)
	DescribeClusterDetail(*string) (*cs.DescribeClusterDetailResponse, error)
	DescribeClusterUserKubeconfig(*string, *cs.DescribeClusterUserKubeconfigRequest) (
		*cs.DescribeClusterUserKubeconfigResponse, error)
}

// CSClient wraps the ACK discovery and connectivity APIs.
type CSClient struct {
	client clusterClient
}

// NewCSClient creates a client using the saved cloud account.
func NewCSClient(account *proto.Account) (*CSClient, error) {
	if account == nil || !accessKeyPattern.MatchString(account.SecretID) ||
		!accessKeyPattern.MatchString(account.SecretKey) {
		return nil, errors.New("alicloud valid AccessKey credentials are required")
	}
	client, err := cs.NewClient(&openapi.Config{
		AccessKeyId:     tea.String(account.SecretID),
		AccessKeySecret: tea.String(account.SecretKey),
		Endpoint:        tea.String(csEndpoint),
		Protocol:        tea.String("https"),
		ConnectTimeout:  tea.Int(5000),
		ReadTimeout:     tea.Int(10000),
	})
	if err != nil {
		return nil, errors.New("alicloud ACK client initialization failed")
	}
	return &CSClient{client: client}, nil
}

// ValidateRegion bounds the region identifier before querying ACK.
func ValidateRegion(region string) error {
	if !regionPattern.MatchString(region) {
		return errors.New("alicloud a valid region is required")
	}
	return nil
}

// GetCloudRegions lists the regions supported by ACK.
func (c *CSClient) GetCloudRegions() ([]*proto.RegionInfo, error) {
	response, err := c.client.DescribeRegions(&cs.DescribeRegionsRequest{AcceptLanguage: tea.String("zh-CN")})
	if err != nil {
		return nil, errors.New("alicloud failed to list ACK regions; check RAM permissions and connectivity")
	}
	if response == nil || response.Body == nil {
		return nil, errors.New("alicloud ACK returned an incomplete region response")
	}
	regions := make([]*proto.RegionInfo, 0, len(response.Body.Regions))
	for _, region := range response.Body.Regions {
		if region == nil || tea.StringValue(region.RegionId) == "" {
			continue
		}
		regions = append(regions, &proto.RegionInfo{
			Region: tea.StringValue(region.RegionId), RegionName: tea.StringValue(region.LocalName),
		})
	}
	return regions, nil
}

// ListClusters lists all clusters in the selected region.
func (c *CSClient) ListClusters(region string) ([]*proto.CloudClusterInfo, error) {
	if err := ValidateRegion(region); err != nil {
		return nil, err
	}
	clusters := make([]*proto.CloudClusterInfo, 0)
	const pageSize int64 = 100
	for page, count := int64(1), int64(0); ; page++ {
		response, err := c.client.DescribeClustersV1(&cs.DescribeClustersV1Request{
			RegionId: tea.String(region), PageNumber: tea.Int64(page), PageSize: tea.Int64(pageSize),
		})
		if err != nil {
			return nil, errors.New("alicloud failed to list ACK clusters; check RAM permissions and connectivity")
		}
		if response == nil || response.Body == nil || response.Body.PageInfo == nil ||
			response.Body.PageInfo.TotalCount == nil || tea.Int32Value(response.Body.PageInfo.TotalCount) < 0 {
			return nil, errors.New("alicloud ACK returned an incomplete cluster list response")
		}
		for _, cluster := range response.Body.Clusters {
			if cluster == nil || tea.StringValue(cluster.ClusterId) == "" ||
				tea.StringValue(cluster.RegionId) != region {
				return nil, errors.New("alicloud ACK returned invalid cluster information")
			}
			clusters = append(clusters, &proto.CloudClusterInfo{
				ClusterID: tea.StringValue(cluster.ClusterId), ClusterName: tea.StringValue(cluster.Name),
				ClusterVersion: tea.StringValue(cluster.CurrentVersion), ClusterType: clusterType(cluster),
				ClusterStatus: tea.StringValue(cluster.State), Location: region,
				ClusterLevel: tea.StringValue(cluster.ClusterSpec),
			})
		}
		count += int64(len(response.Body.Clusters))
		if count >= int64(tea.Int32Value(response.Body.PageInfo.TotalCount)) {
			return clusters, nil
		}
		if len(response.Body.Clusters) == 0 {
			return nil, errors.New("alicloud ACK returned an incomplete paginated cluster list")
		}
	}
}

func clusterType(cluster *cs.DescribeClustersV1ResponseBodyClusters) string {
	typ, profile := tea.StringValue(cluster.ClusterType), tea.StringValue(cluster.Profile)
	if isServerless(typ, profile) {
		return "ASK"
	}
	if strings.EqualFold(typ, "ManagedKubernetes") && (profile == "" || strings.EqualFold(profile, "Default")) {
		return "ACK"
	}
	return typ
}

func isServerless(typ, profile string) bool {
	return strings.EqualFold(typ, "Ask") || strings.EqualFold(profile, "Serverless") ||
		strings.EqualFold(profile, "ask.v2")
}

// GetClusterInfo retrieves cloud cluster details without requiring a running state.
func (c *CSClient) GetClusterInfo(clusterID, region string) (*cs.DescribeClusterDetailResponseBody, error) {
	if err := ValidateRegion(region); err != nil {
		return nil, err
	}
	if !clusterIDPattern.MatchString(clusterID) {
		return nil, errors.New("alicloud a valid cluster ID is required")
	}
	detail, err := c.client.DescribeClusterDetail(tea.String(clusterID))
	if err != nil {
		return nil, errors.New("alicloud failed to query cluster details; check RAM permissions and connectivity")
	}
	if detail == nil || detail.Body == nil || tea.StringValue(detail.Body.ClusterId) != clusterID ||
		tea.StringValue(detail.Body.RegionId) != region {
		return nil, errors.New("alicloud cluster details do not match the selected cluster and region")
	}
	return detail.Body, nil
}

// GetClusterDetail validates the selected cluster before it is used for import.
func (c *CSClient) GetClusterDetail(clusterID, region string) (*cs.DescribeClusterDetailResponseBody, error) {
	detail, err := c.GetClusterInfo(clusterID, region)
	if err != nil {
		return nil, err
	}
	if tea.StringValue(detail.State) != "running" {
		return nil, errors.New("alicloud the selected cluster is not running")
	}
	typ, profile := tea.StringValue(detail.ClusterType), tea.StringValue(detail.Profile)
	if !strings.EqualFold(typ, "ManagedKubernetes") && !strings.EqualFold(typ, "Ask") ||
		!isServerless(typ, profile) && profile != "" && !strings.EqualFold(profile, "Default") {
		return nil, errors.New("alicloud only ACK managed and ASK clusters are supported")
	}
	return detail, nil
}

// GetClusterKubeConfig obtains a short-lived kubeconfig for connectivity checking.
func (c *CSClient) GetClusterKubeConfig(clusterID, region string, isExtranet bool) (string, error) {
	if _, err := c.GetClusterDetail(clusterID, region); err != nil {
		return "", err
	}
	response, err := c.client.DescribeClusterUserKubeconfig(tea.String(clusterID),
		&cs.DescribeClusterUserKubeconfigRequest{
			PrivateIpAddress: tea.Bool(!isExtranet), TemporaryDurationMinutes: tea.Int64(15),
		})
	if err != nil {
		return "", errors.New("alicloud failed to obtain kubeconfig; check RAM permissions and the selected endpoint")
	}
	if response == nil || response.Body == nil || tea.StringValue(response.Body.Config) == "" {
		return "", errors.New("alicloud ACK returned an empty kubeconfig")
	}
	return tea.StringValue(response.Body.Config), nil
}

// GetImportKubeConfig obtains the cloud-issued kubeconfig with its default validity for import.
func (c *CSClient) GetImportKubeConfig(clusterID, region string, isExtranet bool) (string, time.Time, error) {
	if _, err := c.GetClusterDetail(clusterID, region); err != nil {
		return "", time.Time{}, err
	}
	response, err := c.client.DescribeClusterUserKubeconfig(tea.String(clusterID),
		&cs.DescribeClusterUserKubeconfigRequest{PrivateIpAddress: tea.Bool(!isExtranet)})
	if err != nil {
		return "", time.Time{}, errors.New("alicloud failed to obtain kubeconfig; check RAM permissions and the selected endpoint")
	}
	if response == nil || response.Body == nil || tea.StringValue(response.Body.Config) == "" {
		return "", time.Time{}, errors.New("alicloud ACK returned an empty kubeconfig")
	}
	expiration, err := time.Parse(time.RFC3339, tea.StringValue(response.Body.Expiration))
	if err != nil || !expiration.After(time.Now()) {
		return "", time.Time{}, errors.New("alicloud ACK returned an invalid kubeconfig expiration")
	}
	return tea.StringValue(response.Body.Config), expiration, nil
}
