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

package httpsvr

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/emicklei/go-restful"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/manager"

	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud/aliyun"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud/mock"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/common"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/constant"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/generator"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/utils"
	v1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"
)

type bindStatusManager struct {
	manager.Manager
	cli client.Client
}

func (m bindStatusManager) GetClient() client.Client { return m.cli }

type bindStatusListError struct{ client.Client }

func (c bindStatusListError) List(ctx context.Context, list runtime.Object, opts ...client.ListOption) error {
	if _, ok := list.(*v1.ListenerList); ok {
		return errors.New("listener list unavailable")
	}
	return c.Client.List(ctx, list, opts...)
}

// TestCheckBindStatus verifies the Controller and Inspector HTTP responses.
func TestCheckBindStatus(t *testing.T) {
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{v1.AddToScheme, corev1.AddToScheme, appsv1.AddToScheme} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}

	const (
		ingressNS = "allowed"
		backendNS = "backend"
		lbID      = "nlb-test"
		protocol  = constant.ProtocolTCP
		notDone   = "ingress update not finish"
		done      = `{"code":200,"message":"ingress update finished","data":null}`
	)
	podLabels := map[string]string{"app": "backend"}
	backendObjects := []runtime.Object{
		&appsv1.StatefulSet{
			ObjectMeta: metav1.ObjectMeta{Name: "backend", Namespace: backendNS},
			Spec:       appsv1.StatefulSetSpec{Selector: &metav1.LabelSelector{MatchLabels: podLabels}},
		},
		&corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "backend-0", Namespace: backendNS, Labels: podLabels,
				OwnerReferences: []metav1.OwnerReference{{Kind: "StatefulSet", Name: "backend"}}},
			Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "server",
				Ports: []corev1.ContainerPort{{ContainerPort: 4000, HostPort: 24000}}}}},
			Status: corev1.PodStatus{HostIP: "192.0.2.1", PodIP: "192.0.2.2"},
		},
		&corev1.Service{
			ObjectMeta: metav1.ObjectMeta{Name: "backend", Namespace: backendNS},
			Spec: corev1.ServiceSpec{Selector: podLabels,
				Ports: []corev1.ServicePort{{Port: 80, NodePort: 30080}}},
		},
	}
	desired := v1.IngressSpec{
		Rules: []v1.IngressRule{{Protocol: protocol, Port: 5000, Services: []v1.ServiceRoute{{
			ServiceName: "backend", ServiceNamespace: backendNS, ServicePort: 80,
		}}}},
		PortMappings: []v1.IngressPortMapping{{
			WorkloadKind: "StatefulSet", WorkloadName: "backend", WorkloadNamespace: backendNS,
			StartPort: 6000, RsStartPort: 4000, EndIndex: 1, SegmentLength: 3, Protocol: protocol, HostPort: true,
		}},
	}
	tests := []struct {
		name                string
		noStatus, clearSpec bool
		unexempt, failList  bool
		listeners           int
		pending             bool
		code                int
		body                string
	}{
		{name: "partial mapping", listeners: 1, code: 500, body: notDone},
		{name: "pending child", listeners: 2, pending: true, code: 500, body: notDone},
		{name: "all synced across namespaces", listeners: 2, code: 200, body: done},
		{name: "scope without exemption", unexempt: true, listeners: 2, code: 500, body: notDone},
		{name: "cleared rules still have old listeners", clearSpec: true, listeners: 2, code: 500, body: notDone},
		{name: "cleared rules finished", clearSpec: true, code: 200, body: done},
		{name: "query error", noStatus: true, failList: true, code: 500,
			body: "check ingress 'allowed/example' update finish failed, err: get existed listeners from ingress 'allowed/example' failed, err: list listeners ingress example/allowed failed, err listener list unavailable"},
	}
	for _, component := range []string{"controller", "inspector"} {
		for _, tc := range tests {
			t.Run(component+"/"+tc.name, func(t *testing.T) {
				ingress := &v1.Ingress{ObjectMeta: metav1.ObjectMeta{Name: "example", Namespace: ingressNS},
					Spec: desired}
				ingress.Annotations = map[string]string{v1.AnnotationKeyForLoadbalanceIDs: lbID}
				if !tc.noStatus {
					ingress.Status.Loadbalancers = []v1.IngressLoadBalancer{{LoadbalancerID: lbID, Region: "region", DNSName: "nlb-test.example.com"}}
				}
				if tc.clearSpec {
					ingress.Spec = v1.IngressSpec{}
				}
				objects := append([]runtime.Object{ingress}, backendObjects...)
				for i, ports := range [][2]int{{5000, 30080}, {6000, 24000}}[:tc.listeners] {
					listener := syncedBindStatusListener(ingress, lbID, ports[0], ports[1])
					if i == 1 {
						listener.Spec.EndPort = 6002
						listener.Name = common.GetListenerNameWithProtocol(lbID, protocol, ports[0], listener.Spec.EndPort)
						listener.Labels[v1.LabelKeyForIsSegmentListener] = v1.LabelValueTrue
					}
					if tc.pending && i == tc.listeners-1 {
						listener.Status.Status = v1.ListenerStatusNotSynced
					}
					objects = append(objects, listener)
				}
				cli := fake.NewFakeClientWithScheme(scheme, objects...)
				if tc.failList {
					cli = bindStatusListError{cli}
				}
				converter := &generator.IngressListenerConverter{Cli: cli, IsNamespaced: true,
					IsTCPUDPPortReuse: true}
				if !tc.unexempt {
					converter.ExemptNamespaces = map[string]struct{}{ingressNS: {}}
				}
				ws := new(restful.WebService).Path("/ingresscontroller")
				InitRouters(ws, &HttpServerClient{Mgr: bindStatusManager{cli: cli}, IngressLiConverter: converter})
				container := restful.NewContainer()
				container.Add(ws)
				req := httptest.NewRequest(http.MethodGet,
					fmt.Sprintf("/ingresscontroller/api/v1/check_bind_status?ingress_name=%s&ingress_namespace=%s",
						ingress.Name, ingress.Namespace), nil)
				rec := httptest.NewRecorder()
				container.ServeHTTP(rec, req)
				if rec.Code != tc.code || rec.Body.String() != tc.body {
					t.Fatalf("check_bind_status = %d %q, want %d %q", rec.Code, rec.Body.String(), tc.code, tc.body)
				}
			})
		}
	}
}

// TestCheckBindStatusAliyunQUIC compares HTTP status with reconciled HTTPS and QUIC listeners.
func TestCheckBindStatusAliyunQUIC(t *testing.T) {
	const (
		lbID, region = "alb-example", "region"
		namespace    = "default"
		servicePort  = 80
	)
	ctx := context.Background()
	scheme := runtime.NewScheme()
	require.NoError(t, v1.AddToScheme(scheme))
	require.NoError(t, corev1.AddToScheme(scheme))
	labels := map[string]string{"app": "backend"}
	service := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: "backend", Namespace: namespace},
		Spec: corev1.ServiceSpec{Type: corev1.ServiceTypeNodePort, Selector: labels,
			Ports: []corev1.ServicePort{{Port: servicePort, NodePort: 30080}}},
	}
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "backend-0", Namespace: namespace, Labels: labels},
		Status:     corev1.PodStatus{HostIP: "192.0.2.1"},
	}
	cert := &v1.IngressListenerCertificate{Mode: "UNIDIRECTIONAL", CertID: "cert-example"}
	ingress := &v1.Ingress{
		ObjectMeta: metav1.ObjectMeta{Name: "example", Namespace: namespace,
			Annotations: map[string]string{v1.AnnotationKeyForLoadbalanceIDs: lbID}},
		Spec: v1.IngressSpec{Rules: []v1.IngressRule{
			{Port: 443, Protocol: constant.ProtocolHTTPS, Certificate: cert},
			{Port: 443, Protocol: constant.ProtocolQUIC, Certificate: cert, Services: []v1.ServiceRoute{{
				ServiceName: service.Name, ServiceNamespace: service.Namespace, ServicePort: servicePort,
			}}},
		}},
	}
	validater := aliyun.NewAliyunValidater(false)
	ok, msg := validater.IsIngressValid(ingress)
	require.True(t, ok, msg)
	ok, msg = validater.CheckNoConflictsInIngress(ingress)
	require.True(t, ok, msg)
	cli := fake.NewFakeClientWithScheme(scheme, ingress, service, pod)
	lbClient := mock.NewMockLoadBalance(gomock.NewController(t))
	lbClient.EXPECT().IsNamespaced().Return(false).AnyTimes()
	lbClient.EXPECT().DescribeLoadBalancer(region, lbID, "", constant.ProtocolLayerApplication).
		Return(&cloud.LoadBalanceObject{LbID: lbID, Region: region}, nil)
	reconciler, err := generator.NewIngressConverter(&generator.IngressConverterOpt{
		DefaultRegion: region, Cloud: constant.CloudAliyun,
	}, cli, validater, lbClient, nil, nil, nil, nil)
	require.NoError(t, err)
	_, err = reconciler.ProcessUpdateIngress(ingress)
	require.NoError(t, err)
	listeners := &v1.ListenerList{}
	require.NoError(t, cli.List(ctx, listeners))
	require.Len(t, listeners.Items, 2)
	require.ElementsMatch(t, []string{constant.ProtocolHTTPS, constant.ProtocolQUIC},
		[]string{listeners.Items[0].Spec.Protocol, listeners.Items[1].Spec.Protocol})
	for i := range listeners.Items {
		listeners.Items[i].Status.Status = v1.ListenerStatusSynced
		require.NoError(t, cli.Update(ctx, &listeners.Items[i]))
	}

	ws := new(restful.WebService).Path("/ingresscontroller")
	InitRouters(ws, &HttpServerClient{
		Mgr:                bindStatusManager{cli: cli},
		IngressLiConverter: NewBindStatusConverter(cli, constant.CloudAliyun, false, false, "", validater),
	})
	container := restful.NewContainer()
	container.Add(ws)
	req := httptest.NewRequest(http.MethodGet,
		fmt.Sprintf("/ingresscontroller/api/v1/check_bind_status?ingress_name=%s&ingress_namespace=%s",
			ingress.Name, ingress.Namespace), nil)
	rec := httptest.NewRecorder()
	container.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
}

func syncedBindStatusListener(ingress *v1.Ingress, lbID string, port, backendPort int) *v1.Listener {
	return &v1.Listener{
		ObjectMeta: metav1.ObjectMeta{
			Name: common.GetListenerNameWithProtocol(lbID, constant.ProtocolTCP, port, 0), Namespace: ingress.Namespace,
			Labels: map[string]string{utils.GenIngressLabelKey(ingress.Name): v1.LabelValueForIngressName,
				v1.LabelKeyForIsSegmentListener: v1.LabelValueFalse},
		},
		Spec: v1.ListenerSpec{Port: port, Protocol: constant.ProtocolTCP, LoadbalancerID: lbID,
			TargetGroup: &v1.ListenerTargetGroup{TargetGroupProtocol: constant.ProtocolTCP,
				Backends: []v1.ListenerBackend{{IP: "192.0.2.1", Port: backendPort, Weight: v1.DefaultWeight}}}},
		Status: v1.ListenerStatus{Status: v1.ListenerStatusSynced},
	}
}
