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
	"fmt"

	"github.com/Tencent/bk-bcs/bcs-common/common/blog"
	ccs "github.com/zenlayer/zenlayercloud-sdk-go/zenlayercloud/ccs20250901"

	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/cloudprovider"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/utils"
)

// CCSClient wraps the Zenlayer CCS SDK client for querying account SSH key pairs.
type CCSClient struct {
	client *ccs.Client
}

// NewCCSClient initializes a Zenlayer CCS client from cloudprovider CommonOption.
func NewCCSClient(opt *cloudprovider.CommonOption) (*CCSClient, error) {
	conf, err := newSDKConfig(opt)
	if err != nil {
		return nil, err
	}

	cli, err := ccs.NewClient(conf, opt.Account.SecretID, opt.Account.SecretKey)
	if err != nil {
		blog.Errorf("zenlayer NewCCSClient failed: %v", err)
		return nil, fmt.Errorf("%w: could not initialize the Zenlayer CCS client", cloudprovider.ErrCloudInitFailed)
	}

	return &CCSClient{client: cli}, nil
}

// ListKeyPairs queries all SSH key pairs under the Zenlayer account with automatic pagination.
func (cli *CCSClient) ListKeyPairs() ([]*ccs.KeyPair, error) {
	if cli == nil || cli.client == nil {
		return nil, cloudprovider.ErrServerIsNil
	}

	return collectPages(func(page, size int) ([]*ccs.KeyPair, *int, error) {
		req := ccs.NewDescribeKeyPairsRequest()
		req.PageNum = &page
		req.PageSize = &size

		resp, err := cli.client.DescribeKeyPairs(req)
		if err != nil {
			blog.Errorf("zenlayer DescribeKeyPairs page[%d] failed: %s", page, formatZKSErr(err))
			return nil, nil, fmt.Errorf("describe Zenlayer key pairs failed: %s", formatZKSErr(err))
		}
		if resp == nil || resp.Response == nil {
			return nil, nil, cloudprovider.ErrCloudLostResponse
		}

		blog.Infof("RequestId[%s] zenlayer DescribeKeyPairs page[%d] count[%d]",
			utils.StringPtrToString(resp.Response.RequestId), page, len(resp.Response.DataSet))
		return resp.Response.DataSet, resp.Response.TotalCount, nil
	})
}
