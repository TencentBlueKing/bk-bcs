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
	"errors"
	"fmt"
	"regexp"

	"github.com/Tencent/bk-bcs/bcs-common/common/blog"
	zcommon "github.com/zenlayer/zenlayercloud-sdk-go/zenlayercloud/common"
	zks "github.com/zenlayer/zenlayercloud-sdk-go/zenlayercloud/zks20261201"

	proto "github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/api/clustermanager"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/cloudprovider"
)

const (
	defaultHTTPTimeoutSeconds = 10
)

var (
	accessKeyIDPattern     = regexp.MustCompile(`^[A-Za-z0-9_-]{1,256}$`)
	accessKeySecretPattern = regexp.MustCompile(`^[!-~]{1,256}$`)
)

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

// formatZKSErr sanitizes SDK errors into code/message/requestId without leaking credentials.
func formatZKSErr(err error) string {
	var sdkErr *zcommon.ZenlayerCloudSdkError
	if errors.As(err, &sdkErr) {
		return fmt.Sprintf("code=%s message=%s requestId=%s", sdkErr.Code, sdkErr.Message, sdkErr.RequestId)
	}
	return err.Error()
}
