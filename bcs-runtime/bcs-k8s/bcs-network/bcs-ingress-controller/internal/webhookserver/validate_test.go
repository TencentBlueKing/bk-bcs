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

package webhookserver

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud/aliyun"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud/ibm"
	cloudmock "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud/mock"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/conflicthandler"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/constant"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/generator"
	networkextensionv1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"
	"github.com/golang/mock/gomock"
	gocache "github.com/patrickmn/go-cache"
	"github.com/stretchr/testify/require"
	v1 "k8s.io/api/admission/v1"
	k8scorev1 "k8s.io/api/core/v1"
	k8smetav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	k8sfake "sigs.k8s.io/controller-runtime/pkg/client/fake"
)

// TestAliyunPortPoolRegion checks the declared target at the webhook entry point.
func TestAliyunPortPoolRegion(t *testing.T) {
	server := &Server{ingressValidater: aliyun.NewAliyunValidater(false)}
	item := &networkextensionv1.PortPoolItem{
		ItemName: "item", StartPort: 10000, EndPort: 10001, Protocol: constant.ProtocolTCP,
		LoadBalancerIDs: []string{"INVALID!:nlb-example"},
	}
	pool := &networkextensionv1.PortPool{Spec: networkextensionv1.PortPoolSpec{
		PoolItems: []*networkextensionv1.PortPoolItem{item},
	}}
	require.ErrorContains(t, server.checkPortPool(pool), "unsupported for Aliyun PortPool")
	item.LoadBalancerIDs[0] = "cn-example:nlb-example"
	require.NoError(t, server.checkPortPool(pool))
}

func getTestExistedPortPools() []networkextensionv1.PortPool {
	return []networkextensionv1.PortPool{
		{
			ObjectMeta: k8smetav1.ObjectMeta{
				Name:      "pool1",
				Namespace: "ns1",
			},
			Spec: networkextensionv1.PortPoolSpec{
				PoolItems: []*networkextensionv1.PortPoolItem{
					{
						ItemName:        "item1",
						LoadBalancerIDs: []string{"ap-shanghai:lb-0011", "lb-0012", "lb-0013"},
						StartPort:       30000,
						EndPort:         30100,
						SegmentLength:   5,
					},
					{
						ItemName:        "item2",
						LoadBalancerIDs: []string{"lb-0021", "ap-nanjing:lb-0022", "lb-0023"},
						StartPort:       30000,
						EndPort:         30100,
					},
				},
			},
		},
		{
			ObjectMeta: k8smetav1.ObjectMeta{
				Name:      "pool2",
				Namespace: "ns1",
			},
			Spec: networkextensionv1.PortPoolSpec{
				PoolItems: []*networkextensionv1.PortPoolItem{
					{
						ItemName:        "item1",
						LoadBalancerIDs: []string{"ap-shanghai:lb-0031", "lb-0032", "lb-0033"},
						StartPort:       30000,
						EndPort:         30100,
					},
					{
						ItemName:        "item2",
						LoadBalancerIDs: []string{"lb-0031", "ap-nanjing:lb-0032", "lb-0033"},
						StartPort:       30000,
						EndPort:         30100,
						SegmentLength:   2,
					},
				},
			},
		},
	}
}

func getTestConflictIngress() *networkextensionv1.Ingress {
	return &networkextensionv1.Ingress{
		ObjectMeta: k8smetav1.ObjectMeta{
			Name: "occupied-ports", Namespace: "ns2",
			Annotations: map[string]string{networkextensionv1.AnnotationKeyForLoadbalanceIDs: "lb-test1"},
		},
		Spec: networkextensionv1.IngressSpec{
			Rules: []networkextensionv1.IngressRule{
				{Port: 20000, Protocol: "TCP"},
				{Port: 30000, Protocol: "TCP"},
			},
			PortMappings: []networkextensionv1.IngressPortMapping{
				{StartPort: 40000, StartIndex: 0, EndIndex: 1001, Protocol: "TCP"},
			},
		},
	}
}

// TestValidatePortPool test validate port pool
func TestValidatePortPool(t *testing.T) {
	newScheme := runtime.NewScheme()
	require.NoError(t, networkextensionv1.AddToScheme(newScheme))
	cli := k8sfake.NewFakeClientWithScheme(newScheme)
	mockCloud := cloudmock.NewMockLoadBalance(gomock.NewController(t))
	mockCloud.EXPECT().IsNamespaced().Return(false).AnyTimes()
	mockCloud.EXPECT().DescribeLoadBalancer("test-region", "lb-test1", "", constant.ProtocolLayerTransport).
		Return(&cloud.LoadBalanceObject{Region: "test-region", LbID: "lb-test1"}, nil).MinTimes(1)
	eventer := record.NewFakeRecorder(100)
	converter, err := generator.NewIngressConverter(
		&generator.IngressConverterOpt{DefaultRegion: "test-region", Cloud: constant.CloudTencent},
		cli, nil, mockCloud, nil, gocache.New(time.Minute, 0), gocache.New(time.Minute, 0), eventer)
	require.NoError(t, err)
	server := &Server{
		k8sClient:        cli,
		ingressConverter: converter,
		conflictHandler:  conflicthandler.NewConflictHandler(true, false, "test-region", cli, converter, eventer),
	}
	for _, pool := range getTestExistedPortPools() {
		require.NoError(t, cli.Create(context.Background(), &pool), "create %v", pool)
	}
	require.NoError(t, cli.Create(context.Background(), getTestConflictIngress()))
	// The declaring pool owns its generated listener ports and is skipped during an update.
	ownPool := &networkextensionv1.PortPool{
		ObjectMeta: k8smetav1.ObjectMeta{Name: "pool1234", Namespace: "ns2"},
		Spec: networkextensionv1.PortPoolSpec{PoolItems: []*networkextensionv1.PortPoolItem{
			{ItemName: "item1234", LoadBalancerIDs: []string{"lb-test2"}, StartPort: 20000, EndPort: 20001},
		}},
	}
	require.NoError(t, cli.Create(context.Background(), ownPool))

	testCases := []struct {
		title   string
		newPool *networkextensionv1.PortPool
		hasErr  bool
	}{
		{
			title:   "nornal test",
			newPool: &networkextensionv1.PortPool{},
			hasErr:  false,
		},
		{
			title: "conflicts lbids in new port pool",
			newPool: &networkextensionv1.PortPool{
				Spec: networkextensionv1.PortPoolSpec{
					PoolItems: []*networkextensionv1.PortPoolItem{
						{
							ItemName:        "item1",
							LoadBalancerIDs: []string{"lb-test1", "lb-test1"},
							StartPort:       30000,
							EndPort:         31000,
						},
					},
				},
			},
			hasErr: true,
		},
		{
			title: "conflicts lbids in new port pool",
			newPool: &networkextensionv1.PortPool{
				Spec: networkextensionv1.PortPoolSpec{
					PoolItems: []*networkextensionv1.PortPoolItem{
						{
							ItemName:        "item1",
							LoadBalancerIDs: []string{"lb-test1"},
							StartPort:       30000,
							EndPort:         31000,
						},
						{
							ItemName:        "item2",
							LoadBalancerIDs: []string{"lb-test1"},
							StartPort:       30000,
							EndPort:         31000,
						},
					},
				},
			},
			hasErr: true,
		},
		{
			title: "conflicts item name in new port pool",
			newPool: &networkextensionv1.PortPool{
				Spec: networkextensionv1.PortPoolSpec{
					PoolItems: []*networkextensionv1.PortPoolItem{
						{
							ItemName:        "item1",
							LoadBalancerIDs: []string{"lb-test1"},
							StartPort:       30000,
							EndPort:         31000,
						},
						{
							ItemName:        "item1",
							LoadBalancerIDs: []string{"lb-test2"},
							StartPort:       30000,
							EndPort:         31000,
						},
					},
				},
			},
			hasErr: true,
		},
		{
			title: "normal delete item in pool",
			newPool: &networkextensionv1.PortPool{
				ObjectMeta: k8smetav1.ObjectMeta{
					Name:      "pool1",
					Namespace: "ns1",
				},
				Spec: networkextensionv1.PortPoolSpec{
					PoolItems: []*networkextensionv1.PortPoolItem{
						{
							ItemName:        "item1",
							LoadBalancerIDs: []string{"ap-shanghai:lb-0011", "lb-0012", "lb-0013"},
							StartPort:       30000,
							EndPort:         30100,
							SegmentLength:   5,
						},
					},
				},
			},
			hasErr: false,
		},
		{
			title: "error change item in pool",
			newPool: &networkextensionv1.PortPool{
				ObjectMeta: k8smetav1.ObjectMeta{
					Name:      "pool1",
					Namespace: "ns1",
				},
				Spec: networkextensionv1.PortPoolSpec{
					PoolItems: []*networkextensionv1.PortPoolItem{
						{
							ItemName:        "item1",
							LoadBalancerIDs: []string{"ap-shanghai:lb-0011", "lb-99", "lb-0013"},
							StartPort:       30000,
							EndPort:         30100,
							SegmentLength:   2,
						},
						{
							ItemName:        "item2",
							LoadBalancerIDs: []string{"lb-0021", "ap-nanjing:lb-0022", "lb-0023"},
							StartPort:       30000,
							EndPort:         30100,
						},
					},
				},
			},
			hasErr: true,
		},
		{
			title: "same lb id in new pool",
			newPool: &networkextensionv1.PortPool{
				Spec: networkextensionv1.PortPoolSpec{
					PoolItems: []*networkextensionv1.PortPoolItem{
						{
							ItemName:        "item1",
							LoadBalancerIDs: []string{"lb-test2"},
							StartPort:       30000,
							EndPort:         30999,
						},
						{
							ItemName:        "item2",
							LoadBalancerIDs: []string{"lb-test2"},
							StartPort:       31000,
							EndPort:         31999,
						},
					},
				},
			},
			hasErr: false,
		},
		{
			title: "same lb id and conflict port",
			newPool: &networkextensionv1.PortPool{
				Spec: networkextensionv1.PortPoolSpec{
					PoolItems: []*networkextensionv1.PortPoolItem{
						{
							ItemName:        "item1",
							LoadBalancerIDs: []string{"lb-test2"},
							StartPort:       30000,
							EndPort:         31001,
						},
						{
							ItemName:        "item2",
							LoadBalancerIDs: []string{"lb-test2"},
							StartPort:       31000,
							EndPort:         32000,
						},
					},
				},
			},
			hasErr: true,
		},
		{
			title: "conflicts port with other listener",
			newPool: &networkextensionv1.PortPool{
				Spec: networkextensionv1.PortPoolSpec{
					PoolItems: []*networkextensionv1.PortPoolItem{
						{
							ItemName:        "item1",
							LoadBalancerIDs: []string{"lb-test1"},
							StartPort:       20000,
							EndPort:         20100,
						},
					},
				},
			},
			hasErr: true,
		},
		{
			title: "exists listener with itselft",
			newPool: &networkextensionv1.PortPool{
				ObjectMeta: k8smetav1.ObjectMeta{
					Name:      "pool1234",
					Namespace: "ns2",
				},
				Spec: networkextensionv1.PortPoolSpec{
					PoolItems: []*networkextensionv1.PortPoolItem{
						{
							ItemName:        "item1234",
							LoadBalancerIDs: []string{"lb-test2"},
							StartPort:       20000,
							EndPort:         20001,
						},
					},
				},
			},
			hasErr: false,
		},
		{
			title: "conflict with other pool",
			newPool: &networkextensionv1.PortPool{
				ObjectMeta: k8smetav1.ObjectMeta{
					Name:      "pool2",
					Namespace: "ns2",
				},
				Spec: networkextensionv1.PortPoolSpec{
					PoolItems: []*networkextensionv1.PortPoolItem{
						{
							ItemName:        "item1",
							LoadBalancerIDs: []string{"ap-shanghai:lb-0031", "lb-0032", "lb-0033"},
							StartPort:       30000,
							EndPort:         30100,
						},
					},
				},
			},
			hasErr: true,
		},
	}
	for _, test := range testCases {
		t.Run(test.title, func(t *testing.T) {
			err := server.validatePortPool(test.newPool, v1.Update)
			if test.hasErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
		})
	}
	for _, provider := range []struct {
		cloud string
		lbID  string
	}{
		{constant.CloudIBM, "lb-test"},
		{constant.CloudTencent, "lb-test"},
		{constant.CloudAWS, "arn:aws:elasticloadbalancing:us-east-1:123456789012:loadbalancer/net/test/0123456789abcdef"},
	} {
		for _, protocol := range []string{"", constant.ProtocolTCP, constant.ProtocolUDP,
			constant.ProtocolTCPSSL, "TCP,UDP", constant.PortPoolPortProtocolTCPUDP,
			constant.ProtocolHTTP, constant.ProtocolHTTPS} {
			t.Run(provider.cloud+"/protocol="+protocol, func(t *testing.T) {
				converter, err := generator.NewIngressConverter(
					&generator.IngressConverterOpt{DefaultRegion: "test-region", Cloud: provider.cloud},
					cli, nil, mockCloud, nil, gocache.New(time.Minute, 0), gocache.New(time.Minute, 0), eventer)
				require.NoError(t, err)
				var validater cloud.Validater
				var wantErr bool
				switch provider.cloud {
				case constant.CloudIBM:
					validater = ibm.NewValidater()
					wantErr = protocol != "" && protocol != constant.ProtocolTCP
				case constant.CloudAWS:
					wantErr = protocol != constant.ProtocolTCP && protocol != constant.ProtocolUDP
				}
				server := &Server{ingressConverter: converter, ingressValidater: validater}
				pool := &networkextensionv1.PortPool{Spec: networkextensionv1.PortPoolSpec{
					PoolItems: []*networkextensionv1.PortPoolItem{{
						ItemName: "protocol-test", LoadBalancerIDs: []string{provider.lbID},
						StartPort: 30000, EndPort: 30001, Protocol: protocol,
					}},
				}}
				err = server.checkPortPool(pool)
				require.Equal(t, wantErr, err != nil, "checkPortPool() = %v", err)
			})
		}
	}

}

func TestIBMPortPoolAdmission(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := networkextensionv1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	require.NoError(t, k8scorev1.AddToScheme(scheme))
	for _, provider := range []string{constant.CloudIBM, constant.CloudTencent, constant.CloudAWS} {
		for _, update := range []bool{false, true} {
			for _, tc := range []struct {
				name    string
				attr    *networkextensionv1.IngressListenerAttribute
				cert    *networkextensionv1.IngressListenerCertificate
				invalid bool
			}{
				{name: "default"},
				{name: "source_ip", attr: &networkextensionv1.IngressListenerAttribute{
					IBMSessionPersistence: &networkextensionv1.IBMSessionPersistence{Type: "source_ip"}}},
				{name: "health bounds", attr: &networkextensionv1.IngressListenerAttribute{
					HealthCheck: &networkextensionv1.ListenerHealthCheck{Enabled: true, IntervalTime: 60, UnHealthNum: 10}}},
				{name: "interval 61", attr: &networkextensionv1.IngressListenerAttribute{
					HealthCheck: &networkextensionv1.ListenerHealthCheck{Enabled: true, IntervalTime: 61}}, invalid: true},
				{name: "unhealthy 11", attr: &networkextensionv1.IngressListenerAttribute{
					HealthCheck: &networkextensionv1.ListenerHealthCheck{Enabled: true, UnHealthNum: 11}}, invalid: true},
				{name: "SNI", attr: &networkextensionv1.IngressListenerAttribute{SniSwitch: 1}, invalid: true},
				{name: "unsupported rate", attr: &networkextensionv1.IngressListenerAttribute{MaxRate: 1}, invalid: true},
				{name: "certificate", cert: &networkextensionv1.IngressListenerCertificate{}, invalid: true},
			} {
				t.Run(fmt.Sprintf("%s/update=%t/%s", provider, update, tc.name), func(t *testing.T) {
					pool := &networkextensionv1.PortPool{
						ObjectMeta: k8smetav1.ObjectMeta{Name: "admission-pool", Namespace: "default"},
						Spec: networkextensionv1.PortPoolSpec{
							ListenerAttribute: tc.attr,
							PoolItems: []*networkextensionv1.PortPoolItem{{
								ItemName: "item", LoadBalancerIDs: []string{"lb-admission"}, Protocol: constant.ProtocolTCP,
								StartPort: 30000, EndPort: 30001, Certificate: tc.cert,
							}},
						},
					}
					cli := k8sfake.NewFakeClientWithScheme(scheme, ibmAdmissionMetadata())
					operation := v1.Create
					if update {
						operation = v1.Update
						if err := cli.Create(context.Background(), pool.DeepCopy()); err != nil {
							t.Fatal(err)
						}
					}
					mockCloud := cloudmock.NewMockLoadBalance(gomock.NewController(t))
					mockCloud.EXPECT().IsNamespaced().Return(false).AnyTimes()
					mockCloud.EXPECT().DescribeLoadBalancer(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
						Return(&cloud.LoadBalanceObject{Region: "test-region", LbID: "lb-admission"}, nil).AnyTimes()
					eventer := record.NewFakeRecorder(10)
					converter, err := generator.NewIngressConverter(
						&generator.IngressConverterOpt{DefaultRegion: "test-region", Cloud: provider},
						cli, nil, mockCloud, nil, gocache.New(time.Minute, 0), gocache.New(time.Minute, 0), eventer)
					if err != nil {
						t.Fatal(err)
					}
					var validater cloud.Validater
					if provider == constant.CloudIBM {
						validater = ibm.NewValidater()
					}
					server := &Server{k8sClient: cli, ingressConverter: converter, ingressValidater: validater,
						conflictHandler: conflicthandler.NewConflictHandler(true, false, "test-region", cli, converter, eventer)}
					err = server.validatePortPool(pool, operation)
					if (err != nil) != (provider == constant.CloudIBM && tc.invalid) {
						t.Fatalf("validatePortPool() = %v", err)
					}
				})
			}
		}
	}
}

// TestPortPoolItemValidation preserves quantity boundaries and identity error ordering.
func TestPortPoolItemValidation(t *testing.T) {
	cli := k8sfake.NewFakeClient()
	mockCloud := cloudmock.NewMockLoadBalance(gomock.NewController(t))
	mockCloud.EXPECT().IsNamespaced().Return(false).AnyTimes()
	converter, err := generator.NewIngressConverter(
		&generator.IngressConverterOpt{DefaultRegion: "test-region", Cloud: constant.CloudIBM},
		cli, nil, mockCloud, nil, gocache.New(time.Minute, 0), gocache.New(time.Minute, 0), record.NewFakeRecorder(10))
	if err != nil {
		t.Fatal(err)
	}
	server := &Server{ingressConverter: converter, ingressValidater: ibm.NewValidater()}
	for _, tc := range []struct {
		name    string
		segment uint32
		end     uint32
		second  *networkextensionv1.PortPoolItem
		want    string
	}{
		{name: "default segment boundary", end: 4001},
		{name: "default segment overflow", end: 4002, want: "too many port for item item"},
		{name: "single segment boundary", segment: 1, end: 4001},
		{name: "single segment overflow", segment: 1, end: 4002, want: "too many port for item item"},
		{name: "multiple segment boundary", segment: 2, end: 8001},
		{name: "multiple segment overflow", segment: 2, end: 8003, want: "too many port segment for item item"},
		{name: "duplicate identity before protocol", end: 2, second: &networkextensionv1.PortPoolItem{
			ItemName: "item", LoadBalancerIDs: []string{"another-lb"}, StartPort: 2, EndPort: 3,
			Protocol: constant.ProtocolUDP,
		}, want: "duplicated item name item"},
		{name: "invalid lb before protocol", end: 2, second: &networkextensionv1.PortPoolItem{
			ItemName: "other", LoadBalancerIDs: []string{"invalid:lb:identity"}, StartPort: 2, EndPort: 3,
			Protocol: constant.ProtocolUDP,
		}, want: "lbIDStr invalid:lb:identity of item other is invalid"},
		{name: "lb overlap before protocol", end: 2, second: &networkextensionv1.PortPoolItem{
			ItemName: "other", LoadBalancerIDs: []string{"lb-test"}, StartPort: 1, EndPort: 2,
			Protocol: constant.ProtocolUDP,
		}, want: "lbID lb-test of item other conflicts with id of item item"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool := &networkextensionv1.PortPool{Spec: networkextensionv1.PortPoolSpec{
				PoolItems: []*networkextensionv1.PortPoolItem{{
					ItemName: "item", LoadBalancerIDs: []string{"lb-test"}, StartPort: 1,
					EndPort: tc.end, SegmentLength: tc.segment, Protocol: constant.ProtocolTCP,
				}},
			}}
			if tc.second != nil {
				pool.Spec.PoolItems = append(pool.Spec.PoolItems, tc.second)
			}
			got := ""
			if err := server.checkPortPool(pool); err != nil {
				got = err.Error()
			}
			if got != tc.want {
				t.Fatalf("checkPortPool() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestIBMPortPoolOwnershipMismatch(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, k8scorev1.AddToScheme(scheme))
	require.NoError(t, networkextensionv1.AddToScheme(scheme))
	ctx := context.Background()
	old := &networkextensionv1.PortPool{
		ObjectMeta: k8smetav1.ObjectMeta{Name: "example", Namespace: "default"},
		Spec: networkextensionv1.PortPoolSpec{PoolItems: []*networkextensionv1.PortPoolItem{{
			ItemName: "item", LoadBalancerIDs: []string{"fixture-old"}, Protocol: constant.ProtocolTCP,
			StartPort: 30000, EndPort: 30001,
		}}},
		Status: networkextensionv1.PortPoolStatus{Status: constant.PortPoolItemStatusReady},
	}
	cli := k8sfake.NewFakeClientWithScheme(scheme, ibmAdmissionMetadata(), old)
	published := &networkextensionv1.PortPool{}
	key := types.NamespacedName{Namespace: old.Namespace, Name: old.Name}
	require.NoError(t, cli.Get(ctx, key, published))

	base := cloudmock.NewMockLoadBalance(gomock.NewController(t))
	base.EXPECT().IsNamespaced().Return(false).AnyTimes()
	reads := 0
	base.EXPECT().DescribeLoadBalancer("us-south", "fixture-new", "", constant.ProtocolLayerTransport).DoAndReturn(
		func(_, _, _, _ string) (*cloud.LoadBalanceObject, error) {
			reads++
			return nil, fmt.Errorf("ALB subnet is in a different VPC")
		})
	converter, err := generator.NewIngressConverter(&generator.IngressConverterOpt{Cloud: constant.CloudIBM,
		DefaultRegion: "us-south"}, cli, nil, base, nil, nil, nil, nil)
	require.NoError(t, err)
	s := &Server{k8sClient: cli, ingressConverter: converter, ingressValidater: ibm.NewValidater(),
		conflictHandler: conflicthandler.NewConflictHandler(false, false, "us-south", cli, converter, nil)}
	desired := old.DeepCopy()
	desired.Spec.PoolItems[0].LoadBalancerIDs = []string{"fixture-new"}

	err = s.validatePortPool(desired, v1.Update)
	require.ErrorContains(t, err, "ALB subnet is in a different VPC")
	require.Equal(t, 1, reads)
	current := &networkextensionv1.PortPool{}
	require.NoError(t, cli.Get(ctx, key, current))
	require.Equal(t, published, current)
	listeners := &networkextensionv1.ListenerList{}
	require.NoError(t, cli.List(ctx, listeners))
	require.Empty(t, listeners.Items)
}

func TestIBMPortPoolStrictTarget(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, networkextensionv1.AddToScheme(scheme))
	makePool := func(lbID string, deleting, withFinalizer bool) *networkextensionv1.PortPool {
		p := &networkextensionv1.PortPool{
			ObjectMeta: k8smetav1.ObjectMeta{Name: "pool", Namespace: "default"},
			Spec: networkextensionv1.PortPoolSpec{PoolItems: []*networkextensionv1.PortPoolItem{{
				ItemName: "item", LoadBalancerIDs: []string{lbID}, Protocol: constant.ProtocolTCP, StartPort: 30000, EndPort: 30001,
			}}},
		}
		if deleting {
			now := k8smetav1.Now()
			p.DeletionTimestamp = &now
		}
		if withFinalizer {
			p.Finalizers = []string{constant.FinalizerNameBcsIngressController}
		}
		return p
	}
	newSrv := func(m *cloudmock.MockLoadBalance, objs ...runtime.Object) *Server {
		cli := k8sfake.NewFakeClientWithScheme(scheme, objs...)
		conv, err := generator.NewIngressConverter(&generator.IngressConverterOpt{Cloud: constant.CloudIBM, DefaultRegion: "us-south"},
			cli, nil, m, nil, gocache.New(time.Minute, 0), gocache.New(time.Minute, 0), record.NewFakeRecorder(4))
		require.NoError(t, err)
		return &Server{k8sClient: cli, ingressConverter: conv, ingressValidater: ibm.NewValidater(),
			conflictHandler: conflicthandler.NewConflictHandler(false, false, "us-south", cli, conv, nil)}
	}
	mockLB := cloudmock.NewMockLoadBalance(gomock.NewController(t))
	mockLB.EXPECT().IsNamespaced().Return(false).AnyTimes()
	mockLB.EXPECT().DescribeLoadBalancer("us-south", "missing-lb", "", constant.ProtocolLayerTransport).
		Return(nil, cloud.ErrLoadbalancerNotFound).Times(2)
	s := newSrv(mockLB, makePool("ok-lb", false, true))
	require.ErrorContains(t, s.validatePortPool(makePool("missing-lb", false, true), v1.Create), "loadbalancer not found")
	require.ErrorContains(t, s.validatePortPool(makePool("missing-lb", false, true), v1.Update), "loadbalancer not found")

	sClean := newSrv(mockLB, makePool("missing-lb", true, true))
	require.NoError(t, sClean.validatePortPool(makePool("missing-lb", true, false), v1.Update))
}

func TestValidatePortPoolNilConverter(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, networkextensionv1.AddToScheme(scheme))
	cli := k8sfake.NewFakeClientWithScheme(scheme)
	server := &Server{
		k8sClient:       cli,
		conflictHandler: conflicthandler.NewConflictHandler(false, false, "test-region", cli, nil, record.NewFakeRecorder(4)),
	}
	pool := &networkextensionv1.PortPool{
		ObjectMeta: k8smetav1.ObjectMeta{Name: "pool", Namespace: "default"},
	}
	require.NotPanics(t, func() {
		require.NoError(t, server.validatePortPool(pool, v1.Create))
	})
}

// TestAliyunPortPoolTCPSSL checks that a TLS Pod request can use a single-port item with a certificate.
func TestAliyunPortPoolTCPSSL(t *testing.T) {
	ports, err := parserAnnotation("pool/tls TCP_SSL 8080")
	require.NoError(t, err)
	require.Len(t, ports, 1)
	require.Equal(t, "tls", ports[0].itemName)
	s := &Server{ingressValidater: aliyun.NewAliyunValidater(false)}
	for _, tc := range []struct {
		name, mode, ca, want string
		segment              uint32
	}{
		{"single one-way", "UNIDIRECTIONAL", "", "", 0},
		{"single mutual", "MUTUAL", "ca-id", "", 1},
		{"missing CA", "MUTUAL", "", "certCaID", 1},
		{"port segment", "UNIDIRECTIONAL", "", "single port", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			item := &networkextensionv1.PortPoolItem{
				ItemName: "tls", LoadBalancerIDs: []string{"cn-example:nlb-example"},
				Protocol: ports[0].protocol, StartPort: 30000, EndPort: 30010, SegmentLength: tc.segment,
				Certificate: &networkextensionv1.IngressListenerCertificate{Mode: tc.mode, CertID: "server-id", CertCaID: tc.ca},
			}
			err := s.checkPortPool(&networkextensionv1.PortPool{Spec: networkextensionv1.PortPoolSpec{
				PoolItems: []*networkextensionv1.PortPoolItem{item},
			}})
			if tc.want == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, tc.want)
			}
		})
	}
}
