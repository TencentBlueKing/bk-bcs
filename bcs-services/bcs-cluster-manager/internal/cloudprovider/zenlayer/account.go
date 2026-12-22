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
	"errors"
	"regexp"

	"github.com/zenlayer/zenlayercloud-sdk-go/zenlayercloud/common"
	zks "github.com/zenlayer/zenlayercloud-sdk-go/zenlayercloud/zks20261201"

	proto "github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/api/clustermanager"
)

var (
	accessKeyIDPattern     = regexp.MustCompile(`^[A-Za-z0-9_-]{1,256}$`)
	accessKeySecretPattern = regexp.MustCompile(`^[!-~]{1,256}$`)
)

func newZKSConfig() *common.Config {
	debug := false
	conf := common.NewConfig().WithScheme(common.HTTPS).WithTimeout(10).WithRateLimitRetry(0, nil)
	conf.Debug = &debug
	return conf
}

func validateAccessKey(account *proto.Account, conf *common.Config) error {
	if !accessKeyIDPattern.MatchString(account.GetSecretID()) {
		return errors.New("enter a valid Zenlayer AccessKey ID")
	}
	if !accessKeySecretPattern.MatchString(account.GetSecretKey()) {
		return errors.New("enter a valid Zenlayer AccessKey Secret")
	}

	client, err := zks.NewClient(conf, account.GetSecretID(), account.GetSecretKey())
	if err != nil {
		return errors.New("could not initialize the Zenlayer ZKS client")
	}

	status, err := client.DescribeKubernetesServiceStatus(zks.NewDescribeKubernetesServiceStatusRequest())
	if err != nil {
		var sdkErr *common.ZenlayerCloudSdkError
		if errors.As(err, &sdkErr) {
			switch sdkErr.Code {
			case "AUTHFAILURE_SIGNATURE_FAILURE":
				return errors.New("Zenlayer rejected the AccessKey signature. Check the AccessKey ID and Secret")
			case "AUTHFAILURE_UNAUTHORIZED_OPERATION":
				return errors.New("the Zenlayer AccessKey lacks permission to query ZKS service status")
			}
		}
		return errors.New("could not verify the Zenlayer AccessKey. Retry or check the Zenlayer API status")
	}
	if status.Response == nil || status.Response.Enabled == nil {
		return errors.New("Zenlayer returned an incomplete ZKS service status response")
	}

	// A valid AccessKey can belong to a team that has not enabled ZKS.
	return nil
}
