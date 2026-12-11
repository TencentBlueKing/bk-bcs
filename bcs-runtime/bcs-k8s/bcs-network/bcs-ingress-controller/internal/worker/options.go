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

package worker

import (
	"time"

	"k8s.io/client-go/tools/record"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud"
)

// EventHandlerOption handler for listener event
type EventHandlerOption struct {
	Cloud                string
	PendingRetryInterval time.Duration
	Region               string
	LbID                 string
	LbClient             cloud.LoadBalance
	DeleteWithProvider   func(namespace, region, lbID string, remove func() error) error
	K8sCli               client.Client
	ListenerEventer      record.EventRecorder
	IsBulkMode           bool
}
