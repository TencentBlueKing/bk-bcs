/*
 * Tencent is pleased to support the open source community by making Blueking Container Service available.
 * Copyright (C) 2019 THL A29 Limited, a Tencent company. All rights reserved.
 * Licensed under the MIT License (the "License").
 */

package generator

import (
	"context"
	"testing"

	"github.com/golang/mock/gomock"
	k8sappsv1 "k8s.io/api/apps/v1"
	k8scorev1 "k8s.io/api/core/v1"
	k8smetav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8sunstruct "k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	k8sclient "sigs.k8s.io/controller-runtime/pkg/client"
	k8sfake "sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud/aliyun"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud/mock"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/constant"
	networkextensionv1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"
)

func TestAliyunSegmentMappings(t *testing.T) {
	for _, tc := range []struct {
		name, kind, protocol string
		ignoreSegment        bool
	}{
		{"TCP segment", "StatefulSet", constant.ProtocolTCP, false},
		{"UDP segment", "GameStatefulSet", constant.ProtocolUDP, false},
		{"explicit HostPort", "StatefulSet", constant.ProtocolTCP, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			ingress := &networkextensionv1.Ingress{
				ObjectMeta: k8smetav1.ObjectMeta{Name: "ingress1", Namespace: "test", Annotations: map[string]string{
					networkextensionv1.AnnotationKeyForLoadbalanceIDs: "nlb-1",
				}},
				Spec: networkextensionv1.IngressSpec{PortMappings: []networkextensionv1.IngressPortMapping{{
					WorkloadKind: tc.kind, WorkloadName: "backend", WorkloadNamespace: "test",
					StartPort: 3000, RsStartPort: 4000, StartIndex: 0, EndIndex: 1,
					SegmentLength: 3, Protocol: tc.protocol, IsRsPortFixed: tc.ignoreSegment,
					IgnoreSegment: tc.ignoreSegment, HostPort: tc.ignoreSegment,
				}}},
			}
			cli := newAliyunMappingTestClient(t, ingress, tc.kind)
			lb := &cloud.LoadBalanceObject{LbID: "nlb-1", Region: "region", Type: "INTERNAL"}
			lbClient := mock.NewMockLoadBalance(gomock.NewController(t))
			lbClient.EXPECT().IsNamespaced().Return(false).AnyTimes()
			lbClient.EXPECT().DescribeLoadBalancer("region", lb.LbID, "", constant.ProtocolLayerTransport).
				Return(lb, nil).AnyTimes()
			converter, err := NewIngressConverter(&IngressConverterOpt{DefaultRegion: "region", Cloud: constant.CloudAliyun},
				cli, aliyun.NewAliyunValidater(false), lbClient, nil, nil, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := converter.ProcessUpdateIngress(ingress); err != nil {
				t.Fatal(err)
			}
			singles, segments, err := converter.liConverter.GetExistedListeners(ingress.Name, ingress.Namespace)
			if err != nil {
				t.Fatal(err)
			}
			if tc.ignoreSegment {
				assertAliyunHostPortSingles(t, singles, segments)
				return
			}
			assertAliyunSegmentShrink(t, ctx, cli, converter, ingress, singles, segments, tc.protocol)
		})
	}
}

func assertAliyunHostPortSingles(t *testing.T, singles, segments []networkextensionv1.Listener) {
	t.Helper()
	if len(singles) != 3 || len(segments) != 0 {
		t.Fatalf("got %d singles and %d segments", len(singles), len(segments))
	}
	for _, listener := range singles {
		offset := listener.Spec.Port - 3000
		if backend := listener.Spec.TargetGroup.Backends[0]; backend.IP != "192.0.2.30" ||
			backend.Port != 24000+10*offset {
			t.Errorf("port %d backend = %+v", listener.Spec.Port, backend)
		}
	}
}

func assertAliyunSegmentShrink(t *testing.T, ctx context.Context, cli k8sclient.Client,
	converter *IngressConverter, ingress *networkextensionv1.Ingress,
	singles, segments []networkextensionv1.Listener, protocol string) {
	t.Helper()
	if len(segments) != 1 || len(singles) != 0 {
		t.Fatalf("got %d singles and %d segments", len(singles), len(segments))
	}
	segment := &segments[0]
	if segment.Spec.Port != 3000 || segment.Spec.EndPort != 3002 ||
		segment.Spec.Protocol != protocol || segment.Spec.TargetGroup.Backends[0].Port != 4000 {
		t.Fatalf("segment spec = %+v", segment.Spec)
	}
	if err := cli.Get(ctx, k8sclient.ObjectKey{Name: ingress.Name, Namespace: ingress.Namespace}, ingress); err != nil {
		t.Fatal(err)
	}
	ingress.Spec.PortMappings[0].SegmentLength = 2
	if _, err := converter.ProcessUpdateIngress(ingress); err != nil {
		t.Fatal(err)
	}
	assertAliyunSegmentSync(t, ctx, cli, converter, ingress, segment.Name)
}

func assertAliyunSegmentSync(t *testing.T, ctx context.Context, cli k8sclient.Client,
	converter *IngressConverter, ingress *networkextensionv1.Ingress, oldName string) {
	t.Helper()
	_, segments, err := converter.liConverter.GetExistedListeners(ingress.Name, ingress.Namespace)
	if err != nil || len(segments) != 1 || segments[0].Name == oldName ||
		segments[0].Spec.EndPort != 3001 {
		t.Fatalf("shrunk segment = %+v, err = %v", segments, err)
	}
	inspector := &IngressListenerConverter{Cli: cli}
	if ok, err := inspector.CheckIngressUpdateFinish(ingress); err != nil || ok {
		t.Fatalf("pending shrink: done = %t, err = %v", ok, err)
	}
	segments[0].Status.Status = networkextensionv1.ListenerStatusSynced
	if err := cli.Update(ctx, &segments[0]); err != nil {
		t.Fatal(err)
	}
	if ok, err := inspector.CheckIngressUpdateFinish(ingress); err != nil || !ok {
		t.Fatalf("synced shrink: done = %t, err = %v", ok, err)
	}
}

func newAliyunMappingTestClient(t *testing.T, ingress *networkextensionv1.Ingress, kind string) k8sclient.Client {
	t.Helper()
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{k8sappsv1.AddToScheme, k8scorev1.AddToScheme, networkextensionv1.AddToScheme} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}
	labels := map[string]string{"app": "backend"}
	var workload runtime.Object = &k8sappsv1.StatefulSet{
		ObjectMeta: k8smetav1.ObjectMeta{Name: "backend", Namespace: "test"},
		Spec:       k8sappsv1.StatefulSetSpec{Selector: &k8smetav1.LabelSelector{MatchLabels: labels}},
	}
	if kind == "GameStatefulSet" {
		workload = &k8sunstruct.Unstructured{Object: map[string]interface{}{
			"apiVersion": "tkex.tencent.com/v1alpha1", "kind": kind,
			"metadata": map[string]interface{}{"name": "backend", "namespace": "test"},
			"spec": map[string]interface{}{"selector": map[string]interface{}{
				"matchLabels": map[string]interface{}{"app": "backend"},
			}},
		}}
	}
	pod := &k8scorev1.Pod{
		ObjectMeta: k8smetav1.ObjectMeta{Name: "backend-0", Namespace: "test", Labels: labels,
			OwnerReferences: []k8smetav1.OwnerReference{{Kind: kind, Name: "backend"}}},
		Spec: k8scorev1.PodSpec{Containers: []k8scorev1.Container{{Name: "server", Ports: []k8scorev1.ContainerPort{
			{ContainerPort: 4000, HostPort: 24000}, {ContainerPort: 4001, HostPort: 24010},
			{ContainerPort: 4002, HostPort: 24020},
		}}}},
		Status: k8scorev1.PodStatus{PodIP: "192.0.2.20", HostIP: "192.0.2.30"},
	}
	return k8sfake.NewFakeClientWithScheme(scheme, ingress.DeepCopy(), workload, pod)
}
