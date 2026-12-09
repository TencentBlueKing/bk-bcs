package generator

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/constant"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/utils"
	netv1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/intstr"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestL7ListenerCloudDefault(t *testing.T) {
	for _, tc := range []struct {
		name, cloud string
		want        bool
	}{
		{name: "ibm", cloud: constant.CloudIBM, want: false},
		{name: "empty", cloud: "", want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			scheme := runtime.NewScheme()
			if err := corev1.AddToScheme(scheme); err != nil {
				t.Fatal(err)
			}
			svc := &corev1.Service{
				ObjectMeta: metav1.ObjectMeta{Name: "backend", Namespace: "default"},
				Spec: corev1.ServiceSpec{
					Selector: map[string]string{"app": "backend"},
					Ports:    []corev1.ServicePort{{Port: 80, TargetPort: intstr.FromInt(38080)}},
				},
			}
			pod := &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{Name: "backend", Namespace: "default", Labels: map[string]string{"app": "backend"}},
				Spec:       corev1.PodSpec{Containers: []corev1.Container{{Ports: []corev1.ContainerPort{{ContainerPort: 38080, HostPort: 38080}}}}},
				Status: corev1.PodStatus{
					HostIP: "198.18.32.1", PodIP: "198.18.10.1", Phase: corev1.PodRunning,
					ContainerStatuses: []corev1.ContainerStatus{{Name: "backend"}},
				},
			}
			ingress := &netv1.Ingress{
				ObjectMeta: metav1.ObjectMeta{Name: "default-http", Namespace: "default"},
				Spec: netv1.IngressSpec{Rules: []netv1.IngressRule{{
					Protocol: "HTTP", Port: 80,
					Services: []netv1.ServiceRoute{{ServiceName: "backend", ServicePort: 80, IsDirectConnect: true, HostPort: tc.cloud == constant.CloudIBM}},
					Routes:   []netv1.Layer7Route{{Domain: "example.invalid", Path: "/"}},
				}}},
			}
			converter := &IngressListenerConverter{
				Cli:   fake.NewFakeClientWithScheme(scheme, svc, pod),
				Cloud: tc.cloud,
			}
			listeners, seg, err := converter.GenerateListeners(ingress, []*cloud.LoadBalanceObject{{Region: "region", LbID: "lb"}})
			if err != nil {
				t.Fatal(err)
			}
			if len(seg) != 0 || len(listeners) != 1 || listeners[0].Spec.Protocol != "HTTP" {
				t.Fatalf("listeners = %+v, segment = %d", listeners, len(seg))
			}
			if (listeners[0].Spec.TargetGroup != nil) != tc.want {
				t.Fatalf("default target group = %+v, want present = %v", listeners[0].Spec.TargetGroup, tc.want)
			}
		})
	}
}

func TestMappingSegmentCloud(t *testing.T) {
	for _, kind := range []string{"StatefulSet", "GameStatefulSet"} {
		for _, tc := range []struct {
			name, provider, protocol string
			length, rs               int
			fixed, ignore, segment   bool
			backends                 []int
		}{
			{"fixed", constant.CloudIBM, "TCP", 2, 8000, true, false, false, []int{8000, 8001, 8000, 8001}},
			{"offset", constant.CloudIBM, "TCP", 2, 8000, false, false, false, []int{8002, 8003, 8004, 8005}},
			{"default", constant.CloudIBM, "TCP", 2, 0, false, false, false, []int{30002, 30003, 30004, 30005}},
			{"default-fixed", constant.CloudIBM, "TCP", 2, 0, true, false, false, []int{30000, 30001, 30000, 30001}},
			{"mixed-case", constant.CloudIBM, "tCp", 2, 8000, true, false, false, []int{8000, 8001, 8000, 8001}},
			{"explicit-ignore", constant.CloudIBM, "TCP", 2, 8000, true, true, false, []int{8000, 8001, 8000, 8001}},
			{"http default", constant.CloudIBM, "HTTP", 1, 8000, false, false, false, []int{8001, 8002}},
			{"https default", constant.CloudIBM, "HTTPS", 1, 8000, false, false, false, []int{8001, 8002}},
			{"zero-length", constant.CloudIBM, "TCP", 0, 8000, false, false, false, []int{8001, 8002}},
			{"one-length", constant.CloudIBM, "TCP", 1, 8000, false, false, false, []int{8001, 8002}},
			{"other-cloud", constant.CloudAWS, "TCP", 2, 8000, false, false, true, []int{8002, 8004}},
			{"non-tcp", constant.CloudIBM, "UDP", 2, 8000, false, false, true, []int{8002, 8004}},
		} {
			t.Run(kind+"/"+tc.name, func(t *testing.T) {
				scheme := runtime.NewScheme()
				require.NoError(t, corev1.AddToScheme(scheme))
				require.NoError(t, appsv1.AddToScheme(scheme))
				objects := mappingWorkloadPods(kind, tc.provider, tc.protocol, tc.backends)
				ingress := &netv1.Ingress{ObjectMeta: metav1.ObjectMeta{Name: "mapping", Namespace: "default"},
					Spec: netv1.IngressSpec{PortMappings: []netv1.IngressPortMapping{{
						Protocol: tc.protocol, HostPort: tc.provider == constant.CloudIBM, StartPort: 30000, RsStartPort: tc.rs, StartIndex: 1, EndIndex: 3,
						SegmentLength: tc.length, IsRsPortFixed: tc.fixed, IgnoreSegment: tc.ignore,
						WorkloadKind: kind, WorkloadName: "backend", WorkloadNamespace: "default",
					}}}}
				before := ingress.DeepCopy()
				converter := &IngressListenerConverter{Cli: fake.NewFakeClientWithScheme(scheme, objects...), Cloud: tc.provider}
				listeners, segments, err := converter.GenerateListeners(ingress, []*cloud.LoadBalanceObject{{Region: "region", LbID: "lb"}})
				require.NoError(t, err)
				require.Equal(t, before, ingress)
				if tc.segment {
					listeners, segments = segments, listeners
				}
				require.Empty(t, segments)
				require.Len(t, listeners, len(tc.backends))
				length := tc.length
				if length == 0 {
					length = 1
				}
				for i, listener := range listeners {
					port, end, label, ordinal := 30000+length+i, 0, netv1.LabelValueFalse, 1+i/length
					if tc.segment {
						port, label, ordinal = 30000+(i+1)*length, netv1.LabelValueTrue, i+1
						end = port + length - 1
					}
					require.Equal(t, port, listener.Spec.Port)
					require.Equal(t, end, listener.Spec.EndPort)
					require.Equal(t, tc.protocol, listener.Spec.Protocol)
					require.Equal(t, label, listener.Labels[netv1.LabelKeyForIsSegmentListener])
					require.Equal(t, constant.KindIngress, listener.Labels[netv1.LabelKeyForOwnerKind])
					require.Equal(t, ingress.Name, listener.Status.Ingress)
					require.Equal(t, utils.GenIngressLabelKey(ingress.Name), listener.Labels[netv1.LabelKeyForOwnerName])
					wantIP := fmt.Sprintf("198.18.10.%d", ordinal)
					if tc.provider == constant.CloudIBM {
						wantIP = fmt.Sprintf("198.18.32.%d", ordinal)
					}
					group := listener.Spec.TargetGroup
					require.NotNil(t, group)
					require.Len(t, group.Backends, 1)
					require.Equal(t, tc.backends[i], group.Backends[0].Port)
					require.Equal(t, wantIP, group.Backends[0].IP)
				}
			})
		}
	}
}

func mappingWorkloadPods(kind, provider, protocolName string, backends []int) []runtime.Object {
	selector := map[string]string{"app": "backend"}
	var workload runtime.Object = &appsv1.StatefulSet{
		ObjectMeta: metav1.ObjectMeta{Name: "backend", Namespace: "default"},
		Spec:       appsv1.StatefulSetSpec{Selector: &metav1.LabelSelector{MatchLabels: selector}},
	}
	if kind == "GameStatefulSet" {
		workload = &unstructured.Unstructured{Object: map[string]interface{}{
			"apiVersion": "tkex.tencent.com/v1alpha1", "kind": kind,
			"metadata": map[string]interface{}{"name": "backend", "namespace": "default"},
			"spec":     map[string]interface{}{"selector": map[string]interface{}{"matchLabels": map[string]interface{}{"app": "backend"}}},
		}}
	}
	objects := []runtime.Object{workload}
	for ordinal := 1; ordinal < 3; ordinal++ {
		objects = append(objects, &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: fmt.Sprintf("backend-%d", ordinal), Namespace: "default", Labels: selector,
				OwnerReferences: []metav1.OwnerReference{{Kind: kind, Name: "backend"}}},
			Status: corev1.PodStatus{PodIP: fmt.Sprintf("198.18.10.%d", ordinal), HostIP: fmt.Sprintf("198.18.32.%d", ordinal)},
		})
	}
	if provider == constant.CloudIBM {
		protocol := corev1.ProtocolTCP
		if strings.EqualFold(protocolName, "UDP") {
			protocol = corev1.ProtocolUDP
		}
		for _, object := range objects[1:] {
			pod := object.(*corev1.Pod)
			for _, port := range backends {
				pod.Spec.Containers = append(pod.Spec.Containers, corev1.Container{Ports: []corev1.ContainerPort{{ContainerPort: int32(port), HostPort: int32(port), Protocol: protocol}}})
			}
		}
	}
	return objects
}

func TestIBMMappingNodeTarget(t *testing.T) {
	for _, tc := range []struct {
		name, cloud, hostIP, protocol string
		containerPort, hostPort       int32
		wantIP                        string
		wantPort                      int
	}{
		{"valid", constant.CloudIBM, "198.18.32.1", "TCP", 8080, 38080, "198.18.32.1", 38080},
		{"missing-host", constant.CloudIBM, "", "TCP", 8080, 38080, "", 0},
		{"zero-port", constant.CloudIBM, "198.18.32.1", "TCP", 8080, 0, "", 0},
		{"wrong-port", constant.CloudIBM, "198.18.32.1", "TCP", 9090, 38080, "", 0},
		{"negative-port", constant.CloudIBM, "198.18.32.1", "TCP", 8080, -1, "", 0},
		{"aws-fallback", constant.CloudAWS, "198.18.32.1", "TCP", 8080, 0, "198.18.10.1", 8080},
		{"tcp-mixed-case", constant.CloudIBM, "198.18.32.1", "tCp", 8080, 38080, "198.18.32.1", 38080},
		{"udp-mixed-case", constant.CloudIBM, "198.18.32.1", "uDp", 8080, 38080, "198.18.32.1", 38081},
		{"aws-tcp-first-port", constant.CloudAWS, "198.18.32.1", "TCP", 8080, 38080, "198.18.32.1", 38081},
		{"aws-https", constant.CloudAWS, "198.18.32.1", "HTTPS", 8080, 38080, "198.18.32.1", 38080},
	} {
		t.Run(tc.name, func(t *testing.T) {
			scheme := runtime.NewScheme()
			if err := corev1.AddToScheme(scheme); err != nil {
				t.Fatal(err)
			}
			if err := appsv1.AddToScheme(scheme); err != nil {
				t.Fatal(err)
			}
			workload := &appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: "backend", Namespace: "default"}, Spec: appsv1.StatefulSetSpec{Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "backend"}}}}
			pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "backend-0", Namespace: "default", Labels: map[string]string{"app": "backend"}, OwnerReferences: []metav1.OwnerReference{{Kind: "StatefulSet", Name: "backend"}}},
				Spec: corev1.PodSpec{Containers: []corev1.Container{{Ports: []corev1.ContainerPort{{ContainerPort: tc.containerPort, HostPort: tc.hostPort, Protocol: corev1.ProtocolTCP}}}}}, Status: corev1.PodStatus{PodIP: "198.18.10.1", HostIP: tc.hostIP}}
			if tc.cloud == constant.CloudIBM || tc.name == "aws-tcp-first-port" {
				pod.Spec.Containers[0].Ports = append([]corev1.ContainerPort{{ContainerPort: tc.containerPort, HostPort: 38081, Protocol: corev1.ProtocolUDP}}, pod.Spec.Containers[0].Ports...)
			}
			if tc.name == "valid" {
				pod.Status.PodIP = ""
			}
			ingress := &netv1.Ingress{ObjectMeta: metav1.ObjectMeta{Name: "nodes", Namespace: "default"}, Spec: netv1.IngressSpec{PortMappings: []netv1.IngressPortMapping{{Protocol: tc.protocol, HostPort: true, StartPort: 30000, RsStartPort: 8080, EndIndex: 1, WorkloadKind: "StatefulSet", WorkloadName: "backend", WorkloadNamespace: "default"}}}}
			converter := &IngressListenerConverter{Cli: fake.NewFakeClientWithScheme(scheme, workload, pod), Cloud: tc.cloud}
			listeners, _, err := converter.GenerateListeners(ingress, []*cloud.LoadBalanceObject{{Region: "region", LbID: "lb"}})
			if err != nil || len(listeners) != 1 {
				t.Fatalf("listeners=%v err=%v", listeners, err)
			}
			if listeners[0].Spec.TargetGroup == nil {
				t.Fatal("expected target group to be retained")
			}
			backends := listeners[0].Spec.TargetGroup.Backends
			if tc.wantIP == "" {
				if len(backends) != 0 {
					t.Fatalf("expected empty backend, got %v", backends)
				}
				return
			}
			if len(backends) != 1 || backends[0].IP != tc.wantIP || backends[0].Port != tc.wantPort {
				t.Fatalf("backends=%v want %s:%d", backends, tc.wantIP, tc.wantPort)
			}
		})
	}
}

// TestIBMHostPortScope checks host port selection for HTTP mappings.
func TestIBMHostPortScope(t *testing.T) {
	hostIP, podIP := "198.18.32.12", "198.18.32.11"
	pod := &corev1.Pod{
		Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "backend", Ports: []corev1.ContainerPort{
			{ContainerPort: 8080, HostPort: 38081, Protocol: corev1.ProtocolUDP},
			{ContainerPort: 8080, HostPort: 38080, Protocol: corev1.ProtocolTCP},
		}}}},
		Status: corev1.PodStatus{PodIP: podIP, HostIP: hostIP},
	}
	for _, tc := range []struct {
		name, cloud string
		hostPort    bool
		routes      []netv1.IngressPortMappingLayer7Route
		want        []netv1.ListenerBackend
	}{
		{
			name: "aws", cloud: constant.CloudAWS, hostPort: true,
			want: []netv1.ListenerBackend{{IP: hostIP, Port: 38081, Weight: netv1.DefaultWeight}},
		},
		{
			name: "ibm-explicit-route", cloud: constant.CloudIBM, hostPort: true,
			routes: []netv1.IngressPortMappingLayer7Route{{Domain: "example.com", Path: "/game"}},
			want:   []netv1.ListenerBackend{{IP: hostIP, Port: 38080, Weight: netv1.DefaultWeight}},
		},
		{
			name: "ibm-hostport-disabled", cloud: constant.CloudIBM, hostPort: false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			converter := &segmentListenerConverter{
				cloud: tc.cloud, hostPort: tc.hostPort, routes: tc.routes, pod: pod, protocol: "HTTP",
				segmentLength: 1, ingressName: "mapping", ingressNamespace: "default", lbID: "lb",
			}
			listener, err := converter.generateListener(80, 0, 8080)
			require.NoError(t, err)
			assert.Equal(t, "HTTP", listener.Spec.Protocol)
			require.Len(t, listener.Spec.Rules, len(tc.routes))

			group := listener.Spec.TargetGroup
			if len(tc.routes) != 0 {
				require.Nil(t, group)
				rule := listener.Spec.Rules[0]
				assert.Equal(t, tc.routes[0].Domain, rule.Domain)
				assert.Equal(t, tc.routes[0].Path, rule.Path)
				group = rule.TargetGroup
			}
			require.NotNil(t, group)
			t.Logf("listenerProtocol=%s groupProtocol=%s members=%+v", listener.Spec.Protocol, group.TargetGroupProtocol, group.Backends)
			assert.Equal(t, "HTTP", group.TargetGroupProtocol)
			assert.Equal(t, tc.want, group.Backends)
		})
	}
}

// TestIBMIgnoreSegmentHostPort checks port selection when an IBM HTTP mapping expands a declared segment.
func TestIBMIgnoreSegmentHostPort(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, appsv1.AddToScheme(scheme))
	hostIP := "198.18.32.1"
	selector := map[string]string{"app": "backend"}
	workload := &appsv1.StatefulSet{
		ObjectMeta: metav1.ObjectMeta{Name: "backend", Namespace: "default"},
		Spec:       appsv1.StatefulSetSpec{Selector: &metav1.LabelSelector{MatchLabels: selector}},
	}
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "backend-0", Namespace: "default", Labels: selector,
			OwnerReferences: []metav1.OwnerReference{{Kind: "StatefulSet", Name: "backend"}}},
		Spec: corev1.PodSpec{Containers: []corev1.Container{{Ports: []corev1.ContainerPort{
			{ContainerPort: 8080, HostPort: 38081, Protocol: corev1.ProtocolUDP},
			{ContainerPort: 8080, HostPort: 38080, Protocol: corev1.ProtocolTCP},
			{ContainerPort: 8081, HostPort: 38082, Protocol: corev1.ProtocolTCP},
		}}}},
		Status: corev1.PodStatus{PodIP: "198.18.10.1", HostIP: hostIP},
	}
	ingress := &netv1.Ingress{
		ObjectMeta: metav1.ObjectMeta{Name: "mapping", Namespace: "default"},
		Spec: netv1.IngressSpec{PortMappings: []netv1.IngressPortMapping{{
			Protocol: "HTTP", HostPort: true, StartPort: 30000, RsStartPort: 8080, EndIndex: 1,
			SegmentLength: 2, IgnoreSegment: true,
			WorkloadKind: "StatefulSet", WorkloadName: "backend", WorkloadNamespace: "default",
		}}},
	}
	converter := &IngressListenerConverter{Cli: fake.NewFakeClientWithScheme(scheme, workload, pod), Cloud: constant.CloudIBM}
	listeners, segments, err := converter.GenerateListeners(ingress, []*cloud.LoadBalanceObject{{Region: "region", LbID: "lb"}})
	require.NoError(t, err)
	require.Len(t, listeners, 2)
	require.Empty(t, segments)
	for i, wantHostPort := range []int{38080, 38082} {
		spec := listeners[i].Spec
		require.Equal(t, 30000+i, spec.Port, "listener[%d] port", i)
		require.Zero(t, spec.EndPort, "listener[%d] endPort", i)
		require.NotNil(t, spec.TargetGroup, "listener[%d] default target group", i)
		backends := spec.TargetGroup.Backends
		if assert.Len(t, backends, 1, "listener[%d] default target group members", i) {
			assert.Equal(t, hostIP, backends[0].IP, "listener[%d] backend IP", i)
			assert.Equal(t, wantHostPort, backends[0].Port, "listener[%d] backend port", i)
		}
	}
}

func TestIBMMappingPartialPorts(t *testing.T) {
	for _, hostIP := range []string{"198.18.32.1", ""} {
		t.Run("host-ip="+hostIP, func(t *testing.T) {
			pod := &corev1.Pod{
				Spec: corev1.PodSpec{Containers: []corev1.Container{{Ports: []corev1.ContainerPort{
					{ContainerPort: 8081, HostPort: 38080, Protocol: corev1.ProtocolTCP},
				}}}},
				Status: corev1.PodStatus{PodIP: "198.18.10.1", HostIP: hostIP},
			}
			before := pod.DeepCopy()
			converter := &segmentListenerConverter{
				cloud: constant.CloudIBM, pod: pod, hostPort: true, protocol: "TCP",
				startPort: 30000, endPort: 30001, rsStartPort: 8080,
			}
			listeners, err := converter.generateSegmentListener()
			if err != nil || len(listeners) != 2 {
				t.Fatalf("listeners=%v err=%v", listeners, err)
			}
			if converter.pod != pod || !reflect.DeepEqual(pod, before) {
				t.Fatal("conversion mutated shared Pod")
			}
			for i, listener := range listeners {
				if listener.Spec.Port != 30000+i || listener.Spec.TargetGroup == nil || listener.Spec.TargetGroup.TargetGroupProtocol != "TCP" {
					t.Fatalf("listener[%d]=%+v", i, listener)
				}
				var want []netv1.ListenerBackend
				if i == 1 && hostIP != "" {
					want = []netv1.ListenerBackend{{IP: hostIP, Port: 38080, Weight: netv1.DefaultWeight}}
				}
				if !reflect.DeepEqual(listener.Spec.TargetGroup.Backends, want) {
					t.Fatalf("listener[%d] backends=%v want %v", i, listener.Spec.TargetGroup.Backends, want)
				}
			}
		})
	}
}

func TestHostPortProtocol(t *testing.T) {
	pod := &corev1.Pod{Spec: corev1.PodSpec{Containers: []corev1.Container{{Ports: []corev1.ContainerPort{
		{ContainerPort: 8080, HostPort: 38081, Protocol: corev1.ProtocolUDP},
		{ContainerPort: 8080, HostPort: 38080, Protocol: corev1.ProtocolTCP},
	}}}}}
	if got := GetPodHostPortByPort(pod, 8080); got != 38081 {
		t.Fatalf("hostPort = %d, want 38081", got)
	}
	if got := GetPodHostPortByPort(pod, 9090); got != 0 {
		t.Fatalf("missing container port returned %d", got)
	}
}

func TestHTTPSMappingCertAndProtocol(t *testing.T) {
	newConv := func(cloudName string, mapping *netv1.IngressPortMapping) *MappingConverter {
		scheme := runtime.NewScheme()
		require.NoError(t, corev1.AddToScheme(scheme))
		require.NoError(t, appsv1.AddToScheme(scheme))
		wl := &appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: "backend", Namespace: "default"},
			Spec: appsv1.StatefulSetSpec{Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "backend"}}}}
		pod := &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "backend-0", Namespace: "default", Labels: map[string]string{"app": "backend"},
				OwnerReferences: []metav1.OwnerReference{{Kind: "StatefulSet", Name: "backend"}}},
			Spec:   corev1.PodSpec{Containers: []corev1.Container{{Ports: []corev1.ContainerPort{{ContainerPort: 38080, HostPort: 38080}}}}},
			Status: corev1.PodStatus{PodIP: "198.18.10.1", HostIP: "198.18.10.2"},
		}
		mc := NewMappingConverter(fake.NewFakeClientWithScheme(scheme, wl, pod),
			[]*cloud.LoadBalanceObject{{Region: "us-south", LbID: "lb-example"}}, "mapping", "default", mapping, false)
		mc.cloud = cloudName
		return mc
	}
	for _, tc := range []struct {
		name, cloud, mode, ca string
		noRoutes              bool
	}{
		{"implicit one-way", "", "", "", false},
		{"IBM default", constant.CloudIBM, "", "", true},
		{"IBM routed", constant.CloudIBM, "", "", false},
		{"AWS default unchanged", constant.CloudAWS, "", "", true},
		{"explicit one-way", "", "UNIDIRECTIONAL", "", false},
		{"mutual", "", "MUTUAL", "crn:v1:bluemix:public:secrets-manager:us-south:a/example-account:example-instance:secret:example-ca", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cert := &netv1.IngressListenerCertificate{Mode: tc.mode, CertID: "example-cert", CertCaID: tc.ca}
			m := &netv1.IngressPortMapping{WorkloadKind: "StatefulSet", WorkloadName: "backend", WorkloadNamespace: "default",
				Protocol: "HTTPS", StartPort: 443, EndIndex: 1, RsStartPort: 38080, Certificate: cert,
				HostPort: tc.cloud == constant.CloudIBM}
			if !tc.noRoutes {
				m.Routes = []netv1.IngressPortMappingLayer7Route{{Domain: "example.invalid", Path: "/"}}
			}
			before := m.DeepCopy()
			mc := newConv(tc.cloud, m)
			converter := &IngressListenerConverter{Cli: mc.cli, Cloud: tc.cloud}
			ing := &netv1.Ingress{
				ObjectMeta: metav1.ObjectMeta{Name: "mapping", Namespace: "default"},
				Spec:       netv1.IngressSpec{PortMappings: []netv1.IngressPortMapping{*m}},
			}
			ls, _, err := converter.GenerateListeners(ing, mc.lbs)
			require.NoError(t, err)
			require.Len(t, ls, 1)
			require.Equal(t, cert, ls[0].Spec.Certificate)
			require.Equal(t, before, m)
			wantBackend := []netv1.ListenerBackend{{IP: "198.18.10.1", Port: 38080, Weight: 10}}
			if tc.cloud == constant.CloudIBM {
				wantBackend[0].IP = "198.18.10.2"
			}
			if tc.noRoutes && tc.cloud != constant.CloudIBM {
				require.Nil(t, ls[0].Spec.TargetGroup)
			} else if tc.noRoutes {
				require.NotNil(t, ls[0].Spec.TargetGroup)
				require.Equal(t, "HTTPS", ls[0].Spec.TargetGroup.TargetGroupProtocol)
				require.Equal(t, wantBackend, ls[0].Spec.TargetGroup.Backends)
			} else {
				require.Nil(t, ls[0].Spec.TargetGroup)
				require.Len(t, ls[0].Spec.Rules, 1)
				require.Equal(t, wantBackend, ls[0].Spec.Rules[0].TargetGroup.Backends)
			}
		})
	}
	cert := &netv1.IngressListenerCertificate{Mode: "MUTUAL", CertID: "example-cert", CertCaID: "example-ca"}
	for _, tc := range []struct {
		name, cloud, want string
		attr              *netv1.IngressListenerAttribute
	}{
		{"IBM implicit secure", constant.CloudIBM, "HTTPS", nil},
		{"IBM plain backend", constant.CloudIBM, "HTTP", &netv1.IngressListenerAttribute{BackendInsecure: true}},
		{"AWS unchanged", constant.CloudAWS, "HTTPS", &netv1.IngressListenerAttribute{BackendInsecure: true}},
		{"GCP unchanged", constant.CloudGCP, "HTTPS", &netv1.IngressListenerAttribute{BackendInsecure: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := &netv1.IngressPortMapping{
				WorkloadKind: "StatefulSet", WorkloadName: "backend", WorkloadNamespace: "default",
				Protocol: "HTTPS", StartPort: 443, EndIndex: 1, RsStartPort: 38080, HostPort: true, Certificate: cert,
				Routes: []netv1.IngressPortMappingLayer7Route{
					{Domain: "plain.example.invalid", Path: "/", ListenerAttribute: tc.attr},
					{Domain: "secure.example.invalid", Path: "/", ListenerAttribute: &netv1.IngressListenerAttribute{}},
				},
			}
			before := m.DeepCopy()
			mc := newConv(tc.cloud, m)
			converter := &IngressListenerConverter{Cli: mc.cli, Cloud: tc.cloud}
			ing := &netv1.Ingress{
				ObjectMeta: metav1.ObjectMeta{Name: "mapping", Namespace: "default"},
				Spec:       netv1.IngressSpec{PortMappings: []netv1.IngressPortMapping{*m}},
			}
			ls, _, err := converter.GenerateListeners(ing, mc.lbs)
			require.NoError(t, err)
			require.Equal(t, tc.want, ls[0].Spec.Rules[0].TargetGroup.TargetGroupProtocol)
			require.Equal(t, "HTTPS", ls[0].Spec.Rules[1].TargetGroup.TargetGroupProtocol)
			require.Equal(t, before.Routes[0].ListenerAttribute, ls[0].Spec.Rules[0].ListenerAttribute)
			require.Equal(t, []netv1.ListenerBackend{{IP: "198.18.10.2", Port: 38080, Weight: 10}}, ls[0].Spec.Rules[0].TargetGroup.Backends)
			require.Equal(t, before, m)
		})
	}
}
