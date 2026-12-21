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

package ibm

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/constant"
	networkextensionv1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"
)

func TestValidaterWithRegion(t *testing.T) {
	tests := []struct {
		name          string
		defaultRegion string
		annotations   map[string]string
		wantOK        bool
		wantMsg       string
	}{
		{
			name:          "matching region in lbids",
			defaultRegion: "us-south",
			annotations: map[string]string{
				networkextensionv1.AnnotationKeyForLoadbalanceIDs: "us-south:lb-1, lb-2",
			},
			wantOK: true,
		},
		{
			name:          "mismatched region in lbids",
			defaultRegion: "us-south",
			annotations: map[string]string{
				networkextensionv1.AnnotationKeyForLoadbalanceIDs: "us-south:lb-1, us-east:lb-2",
			},
			wantOK:  false,
			wantMsg: `IBM load balancer target "us-east:lb-2" does not match deployment region "us-south"`,
		},
		{
			name:          "mismatched region in lbnames",
			defaultRegion: "us-south",
			annotations: map[string]string{
				networkextensionv1.AnnotationKeyForLoadbalanceNames: "eu-de:alb-main",
			},
			wantOK:  false,
			wantMsg: `IBM load balancer target "eu-de:alb-main" does not match deployment region "us-south"`,
		},
		{
			name:          "empty default region skips check",
			defaultRegion: "",
			annotations: map[string]string{
				networkextensionv1.AnnotationKeyForLoadbalanceIDs: "eu-de:lb-1",
			},
			wantOK: true,
		},
		{
			name:          "multi-colon target rejected",
			defaultRegion: "us-south",
			annotations: map[string]string{
				networkextensionv1.AnnotationKeyForLoadbalanceIDs: "a:b:c",
			},
			wantOK:  false,
			wantMsg: `IBM load balancer target "a:b:c" is invalid`,
		},
		{
			name:          "empty region prefix rejected",
			defaultRegion: "us-south",
			annotations: map[string]string{
				networkextensionv1.AnnotationKeyForLoadbalanceIDs: ":lb-1",
			},
			wantOK:  false,
			wantMsg: `IBM load balancer target ":lb-1" is invalid`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			v := NewValidaterWithRegion(tc.defaultRegion)
			ing := &networkextensionv1.Ingress{
				ObjectMeta: metav1.ObjectMeta{
					Name:        "ing",
					Namespace:   "default",
					Annotations: tc.annotations,
				},
				Spec: networkextensionv1.IngressSpec{
					Rules: []networkextensionv1.IngressRule{{Port: 80, Protocol: constant.ProtocolTCP}},
				},
			}
			ok, msg := v.IsIngressValid(ing)
			assert.Equal(t, tc.wantOK, ok, msg)
			if tc.wantMsg != "" {
				assert.Equal(t, tc.wantMsg, msg)
			}
		})
	}

	t.Run("nil ingress rejected", func(t *testing.T) {
		v := NewValidaterWithRegion("us-south")
		ok, msg := v.IsIngressValid(nil)
		assert.False(t, ok)
		assert.Equal(t, "ingress cannot be empty", msg)

		ok, msg = v.CheckNoConflictsInIngress(nil)
		assert.False(t, ok)
		assert.Equal(t, "ingress cannot be empty", msg)
	})
}

func TestValidatePortPool(t *testing.T) {
	certCRN := "crn:v1:bluemix:public:secrets-manager:us-south:a/acct:inst:secret:s1"
	tests := []struct {
		name    string
		region  string
		pool    *networkextensionv1.PortPool
		wantErr string
	}{
		{
			name:   "valid tcp and empty protocol",
			region: "us-south",
			pool: &networkextensionv1.PortPool{
				Spec: networkextensionv1.PortPoolSpec{
					ListenerAttribute: &networkextensionv1.IngressListenerAttribute{LbPolicy: "WRR"},
					PoolItems: []*networkextensionv1.PortPoolItem{
						{ItemName: "a", Protocol: constant.ProtocolTCP, LoadBalancerIDs: []string{"us-south:lb-1"}},
						{ItemName: "b", Protocol: "", LoadBalancerIDs: []string{"lb-2"}},
					},
				},
			},
		},
		{
			name:   "sni attr rejected",
			region: "us-south",
			pool: &networkextensionv1.PortPool{
				Spec: networkextensionv1.PortPoolSpec{
					ListenerAttribute: &networkextensionv1.IngressListenerAttribute{SniSwitch: 1},
				},
			},
			wantErr: "listenerAttribute.sniSwitch",
		},
		{
			name:   "certificate on item rejected",
			region: "us-south",
			pool: &networkextensionv1.PortPool{
				Spec: networkextensionv1.PortPoolSpec{
					PoolItems: []*networkextensionv1.PortPoolItem{
						{
							ItemName:    "tls-item",
							Protocol:    constant.ProtocolTCP,
							Certificate: &networkextensionv1.IngressListenerCertificate{CertID: certCRN},
						},
					},
				},
			},
			wantErr: "certificate of item tls-item is unsupported for IBM PortPool",
		},
		{
			name:   "udp protocol rejected",
			region: "us-south",
			pool: &networkextensionv1.PortPool{
				Spec: networkextensionv1.PortPoolSpec{
					PoolItems: []*networkextensionv1.PortPoolItem{
						{ItemName: "udp-item", Protocol: constant.ProtocolUDP},
					},
				},
			},
			wantErr: "protocol UDP of item udp-item invalid for IBM",
		},
		{
			name:   "region mismatch rejected",
			region: "us-south",
			pool: &networkextensionv1.PortPool{
				Spec: networkextensionv1.PortPoolSpec{
					PoolItems: []*networkextensionv1.PortPoolItem{
						{ItemName: "cross-region", Protocol: constant.ProtocolTCP, LoadBalancerIDs: []string{"us-east:lb-9"}},
					},
				},
			},
			wantErr: `IBM load balancer target "us-east:lb-9" does not match deployment region "us-south"`,
		},
		{
			name:   "empty lb id rejected",
			region: "us-south",
			pool: &networkextensionv1.PortPool{
				Spec: networkextensionv1.PortPoolSpec{
					PoolItems: []*networkextensionv1.PortPoolItem{
						{ItemName: "empty-lb", Protocol: constant.ProtocolTCP, LoadBalancerIDs: []string{" "}},
					},
				},
			},
			wantErr: "IBM load balancer target cannot be empty",
		},
		{
			name:   "multi-colon lb id rejected",
			region: "us-south",
			pool: &networkextensionv1.PortPool{
				Spec: networkextensionv1.PortPoolSpec{
					PoolItems: []*networkextensionv1.PortPoolItem{
						{ItemName: "bad-lb", Protocol: constant.ProtocolTCP, LoadBalancerIDs: []string{"a:b:c"}},
					},
				},
			},
			wantErr: `IBM load balancer target "a:b:c" is invalid`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			v := NewValidaterWithRegion(tc.region)
			err := v.ValidatePortPool(tc.pool)
			if tc.wantErr == "" {
				assert.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantErr)
		})
	}
}

func TestValidater(t *testing.T) {
	v := NewValidater()
	certCRN := "crn:v1:bluemix:public:secrets-manager:us-south:a/acct:inst:secret:s1"
	valid := &networkextensionv1.Ingress{
		ObjectMeta: metav1.ObjectMeta{Name: "ing", Namespace: "default"},
		Spec: networkextensionv1.IngressSpec{
			Rules: []networkextensionv1.IngressRule{
				{Port: 80, Protocol: constant.ProtocolHTTP, Routes: []networkextensionv1.Layer7Route{{
					Domain: "a.example", Path: "/api/*",
					ListenerAttribute: &networkextensionv1.IngressListenerAttribute{Priority: 2, BackendInsecure: true},
				}}},
				{Port: 443, Protocol: constant.ProtocolHTTPS, Certificate: &networkextensionv1.IngressListenerCertificate{Mode: tlsModeUnidirectional, CertID: certCRN}},
			},
		},
	}
	ok, msg := v.IsIngressValid(valid)
	assert.True(t, ok, msg)
	ok, msg = v.CheckNoConflictsInIngress(valid)
	assert.True(t, ok, msg)

	badProto := valid.DeepCopy()
	badProto.Spec.Rules[0].Protocol = constant.ProtocolUDP
	ok, _ = v.IsIngressValid(badProto)
	assert.False(t, ok)

	noHostPort := valid.DeepCopy()
	noHostPort.Spec.Rules[0].Routes[0].Services = []networkextensionv1.ServiceRoute{{ServiceName: "s", IsDirectConnect: true}}
	ok, msg = v.IsIngressValid(noHostPort)
	assert.False(t, ok)
	assert.Contains(t, msg, "HostPort")

	dupPort := valid.DeepCopy()
	dupPort.Spec.Rules[1].Port = 80
	ok, _ = v.CheckNoConflictsInIngress(dupPort)
	assert.False(t, ok)

	dupPrio := valid.DeepCopy()
	dupPrio.Spec.Rules[0].Routes = append(dupPrio.Spec.Rules[0].Routes, networkextensionv1.Layer7Route{
		Domain: "b.example", Path: "/api/*",
		ListenerAttribute: &networkextensionv1.IngressListenerAttribute{Priority: 2},
	})
	ok, msg = v.IsIngressValid(dupPrio)
	assert.False(t, ok)
	assert.Contains(t, msg, "priority")

	for _, tc := range []struct {
		name, proto string
		segLen      int
		ignore      bool
		wantOK      bool
	}{
		{"http segment rejected", constant.ProtocolHTTP, 2, false, false},
		{"lowercase http segment rejected", "http", 2, false, false},
		{"https segment rejected", constant.ProtocolHTTPS, 2, false, false},
		{"http segmentLen 1 allowed", constant.ProtocolHTTP, 1, false, true},
		{"http ignoreSegment allowed", constant.ProtocolHTTP, 2, true, true},
		{"https ignoreSegment allowed", constant.ProtocolHTTPS, 2, true, true},
		{"tcp segment allowed", constant.ProtocolTCP, 2, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ing := &networkextensionv1.Ingress{
				ObjectMeta: metav1.ObjectMeta{Name: "map-ing", Namespace: "default"},
				Spec: networkextensionv1.IngressSpec{
					PortMappings: []networkextensionv1.IngressPortMapping{{
						WorkloadKind: "StatefulSet", WorkloadName: "sts", WorkloadNamespace: "default",
						StartPort: 28000, StartIndex: 0, EndIndex: 1, SegmentLength: tc.segLen,
						IgnoreSegment: tc.ignore, HostPort: true, Protocol: tc.proto,
					}},
				},
			}
			if tc.proto == constant.ProtocolHTTPS {
				ing.Spec.PortMappings[0].Certificate = &networkextensionv1.IngressListenerCertificate{Mode: tlsModeUnidirectional, CertID: certCRN}
			}
			gotOK, gotMsg := v.IsIngressValid(ing)
			assert.Equal(t, tc.wantOK, gotOK, gotMsg)
			if !tc.wantOK {
				assert.Contains(t, gotMsg, "portMappings.ignoreSegment")
			}
		})
	}
}

func TestProjectIngressPorts(t *testing.T) {
	certCRN := "crn:v1:bluemix:public:secrets-manager:us-south:a/acct:inst:secret:s1"
	tests := []struct {
		name    string
		ing     *networkextensionv1.Ingress
		want    []cloud.PortRange
		wantErr string
	}{
		{
			name: "rules mappings and sni helpers",
			ing: &networkextensionv1.Ingress{
				Spec: networkextensionv1.IngressSpec{
					Rules: []networkextensionv1.IngressRule{
						{
							Port:              443,
							Protocol:          constant.ProtocolTCP,
							ListenerAttribute: &networkextensionv1.IngressListenerAttribute{SniSwitch: 1},
							Routes: []networkextensionv1.Layer7Route{{
								Domain:            "a.example.invalid",
								Certificate:       &networkextensionv1.IngressListenerCertificate{Mode: tlsModeUnidirectional, CertID: certCRN},
								ListenerAttribute: &networkextensionv1.IngressListenerAttribute{IBMSNIListenerPort: 10443},
							}},
						},
					},
					PortMappings: []networkextensionv1.IngressPortMapping{
						{StartPort: 30000, StartIndex: 0, EndIndex: 2, SegmentLength: 5, Protocol: constant.ProtocolTCP, HostPort: true},
						{StartPort: 31000, StartIndex: 2, EndIndex: 2, SegmentLength: 1, Protocol: constant.ProtocolTCP, HostPort: true},
					},
				},
			},
			want: []cloud.PortRange{
				{StartPort: 443, EndPort: 444, Protocol: constant.ProtocolTCP},
				{StartPort: 30000, EndPort: 30010, Protocol: constant.ProtocolTCP},
				{StartPort: 10443, EndPort: 10444, Protocol: constant.ProtocolHTTPS},
			},
		},
		{
			name:    "nil ingress returns error",
			ing:     nil,
			wantErr: "ingress cannot be empty",
		},
		{
			name: "invalid rule port returns error",
			ing: &networkextensionv1.Ingress{
				Spec: networkextensionv1.IngressSpec{
					Rules: []networkextensionv1.IngressRule{{Port: 0, Protocol: constant.ProtocolTCP}},
				},
			},
			wantErr: "must be within 1-65535",
		},
	}

	v := NewValidater()
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ranges, err := v.ProjectIngressPorts(tc.ing)
			if tc.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, ranges)
		})
	}
}

func TestValidatePodPortEntry(t *testing.T) {
	pod := &corev1.Pod{
		Spec: corev1.PodSpec{
			Containers: []corev1.Container{{
				Name: "app",
				Ports: []corev1.ContainerPort{
					{ContainerPort: 8080, HostPort: 8080, Protocol: corev1.ProtocolTCP},
					{ContainerPort: 8081, HostPort: 0, Protocol: corev1.ProtocolTCP},
					{ContainerPort: 8082, HostPort: 18082},
				},
			}},
		},
	}
	tests := []struct {
		name          string
		protocol      string
		containerPort int
		hostPort      bool
		portLabel     string
		wantErr       string
	}{
		{"valid tcp hostport", constant.ProtocolTCP, 8080, true, "8080", ""},
		{"omitted container protocol defaults to tcp", constant.ProtocolTCP, 8082, true, "8082", ""},
		{"non-tcp rejected", constant.ProtocolUDP, 8080, true, "8080", "IBM only supports TCP in port pool annotations, got UDP"},
		{"missing hostport flag", constant.ProtocolTCP, 8080, false, "8080", "port 8080 requires /hostport in annotation " + constant.AnnotationForPortPoolPorts},
		{"zero hostport rejected", constant.ProtocolTCP, 8081, true, "8081", "port 8081 requires positive spec.containers[].ports[].hostPort"},
	}

	v := NewValidater()
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := v.ValidatePodPortEntry(pod, tc.protocol, tc.containerPort, tc.hostPort, tc.portLabel)
			if tc.wantErr == "" {
				assert.NoError(t, err)
				return
			}
			assert.EqualError(t, err, tc.wantErr)
		})
	}
}

func TestValidatePodHostPortRange(t *testing.T) {
	pod := &corev1.Pod{
		Spec: corev1.PodSpec{
			Containers: []corev1.Container{{
				Name: "app",
				Ports: []corev1.ContainerPort{
					{ContainerPort: 8080, HostPort: 18080, Protocol: corev1.ProtocolTCP},
					{ContainerPort: 8081, HostPort: 18081},
					{ContainerPort: 8082, HostPort: 18090, Protocol: corev1.ProtocolTCP},
				},
			}},
		},
	}
	tests := []struct {
		name       string
		pod        *corev1.Pod
		startPort  int
		segmentLen int
		protocol   string
		wantErr    string
	}{
		{"nil pod allowed", nil, 8080, 2, constant.ProtocolTCP, ""},
		{"contiguous range with default tcp valid", pod, 8080, 2, constant.ProtocolTCP, ""},
		{"single port with zero segLen valid", pod, 8080, 0, constant.ProtocolTCP, ""},
		{"non-tcp protocol rejected", pod, 8080, 1, constant.ProtocolUDP, "IBM only supports TCP in port pool bindings, got UDP"},
		{"non-contiguous range rejected", pod, 8080, 3, constant.ProtocolTCP, "port 8082 requires positive continuous hostPort range"},
		{"missing start port rejected", pod, 9000, 1, constant.ProtocolTCP, "port 9000 requires positive continuous hostPort range"},
	}

	v := NewValidater()
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := v.ValidatePodHostPortRange(tc.pod, tc.startPort, tc.segmentLen, tc.protocol, true)
			if tc.wantErr == "" {
				assert.NoError(t, err)
				return
			}
			assert.EqualError(t, err, tc.wantErr)
		})
	}
}
