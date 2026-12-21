package portbindingcontroller

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/common"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/constant"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/option"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/portpoolcache"
	netext "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestBindingPublicEntry(t *testing.T) {
	for _, tc := range []struct {
		name, cloud, kind, hostIP, podIP string
		hostPort                         bool
		port                             int32
		nodeIP                           string
		valid                            bool
		wantIP                           string
		wantPort                         int
	}{
		{"pod host port", constant.CloudIBM, "pod", "198.18.10.1", "198.18.20.1", true, 38080, "", true, "198.18.10.1", 38080},
		{"pod missing host ip", constant.CloudIBM, "pod", "", "198.18.20.1", true, 38080, "", false, "", 0},
		{"pod missing host port", constant.CloudIBM, "pod", "198.18.10.1", "198.18.20.1", true, 0, "", false, "", 0},
		{"pod overlay", constant.CloudIBM, "pod", "198.18.10.1", "198.18.20.1", false, 38080, "", false, "", 0},
		{"pod host ip without pod ip", constant.CloudIBM, "pod", "198.18.10.1", "", true, 38080, "", true, "198.18.10.1", 38080},
		{"pod no address", constant.CloudIBM, "pod", "", "", true, 38080, "", false, "", 0},
		{"node internal address", constant.CloudIBM, "node", "", "", false, 0, "198.18.10.2", true, "198.18.10.2", 8080},
		{"node missing address", constant.CloudIBM, "node", "", "", false, 0, "", false, "", 0},
		{"other cloud overlay", constant.CloudAWS, "pod", "198.18.10.1", "198.18.20.1", false, 38080, "", true, "198.18.20.1", 8080},
		{"other cloud missing host port", constant.CloudAWS, "pod", "198.18.10.1", "198.18.20.1", true, 0, "", true, "198.18.20.1", 8080},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			item := &netext.PortBindingItem{PoolName: "pool", PoolNamespace: "default", PoolItemName: "item", Protocol: constant.ProtocolTCP, StartPort: 39000, RsStartPort: 8080, HostPort: tc.hostPort, PoolItemLoadBalancers: []*netext.IngressLoadBalancer{{LoadbalancerID: "lb"}}}
			encoded, err := json.Marshal([]*netext.PortBindingItem{item})
			require.NoError(t, err)
			meta := metav1.ObjectMeta{Name: "backend", Namespace: "default", Annotations: map[string]string{constant.AnnotationForPortPool: "pool", constant.AnnotationForPortPoolBindings: string(encoded)}}
			var backend runtime.Object
			if tc.kind == "pod" {
				backend = &corev1.Pod{ObjectMeta: meta, Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "server", Ports: []corev1.ContainerPort{{ContainerPort: 8080, HostPort: tc.port, Protocol: corev1.ProtocolTCP}}}}}, Status: corev1.PodStatus{PodIP: tc.podIP, HostIP: tc.hostIP}}
			} else {
				meta.Namespace = ""
				node := &corev1.Node{ObjectMeta: meta}
				if tc.nodeIP != "" {
					node.Status.Addresses = []corev1.NodeAddress{{Type: corev1.NodeInternalIP, Address: tc.nodeIP}}
				}
				backend = node
			}
			pool := &netext.PortPool{ObjectMeta: metav1.ObjectMeta{Name: "pool", Namespace: "default"}}
			ln := &netext.Listener{ObjectMeta: metav1.ObjectMeta{Name: common.GetListenerNameWithProtocol("lb", constant.ProtocolTCP, 39000, 0), Namespace: "default"}}
			binding := &netext.PortBinding{ObjectMeta: metav1.ObjectMeta{Name: "backend", Namespace: "default", UID: "binding-identity"}, Spec: netext.PortBindingSpec{PortBindingList: []*netext.PortBindingItem{item}}}
			// An invalid current target must not inherit a previous Ready projection.
			if !tc.valid {
				binding.Status.Status = constant.PortBindingStatusReady
			}
			scheme := runtime.NewScheme()
			require.NoError(t, netext.AddToScheme(scheme))
			require.NoError(t, corev1.AddToScheme(scheme))
			objects := []runtime.Object{backend, pool, ln}
			if !tc.valid {
				objects = append(objects, binding)
			}
			cli := fake.NewFakeClientWithScheme(scheme, objects...)
			events := &bindingEventCapture{EventRecorder: record.NewFakeRecorder(100)}
			reconciler := NewPortBindingReconciler(
				ctx, cli, portpoolcache.NewCache(tc.cloud), events, NewNodePortBindingCache(cli),
				&option.ControllerOption{Cloud: tc.cloud, NodePortBindingNs: "default"})
			key := client.ObjectKey{Name: "backend", Namespace: "default"}
			for i := 0; i < 3; i++ {
				_, err = reconciler.Reconcile(ctrl.Request{NamespacedName: key})
				require.NoError(t, err)
			}
			require.NoError(t, cli.Get(ctx, key, binding))
			require.NotEqual(t, constant.PortBindingStatusReady, binding.Status.Status)
			configurationError := tc.cloud == constant.CloudIBM && tc.kind == "pod" && (!tc.hostPort || tc.port <= 0)
			if configurationError {
				require.NotEmpty(t, events.bindings)
				for _, actual := range events.bindings {
					require.Equal(t, binding.Name, actual.Name)
					require.Equal(t, binding.Namespace, actual.Namespace)
					require.Equal(t, binding.UID, actual.UID)
					require.Equal(t, binding.Spec, actual.Spec)
				}
				require.Contains(t, events.messages[0], "8080")
				if !tc.hostPort {
					require.Contains(t, events.messages[0], "/hostport")
				} else {
					require.Contains(t, events.messages[0], "spec.containers[].ports[].hostPort")
				}
			} else {
				require.Empty(t, events.bindings)
			}
			if tc.name == "pod missing host ip" {
				pod := &corev1.Pod{}
				require.NoError(t, cli.Get(ctx, key, pod))
				pod.Status.HostIP = "198.18.10.1"
				require.NoError(t, cli.Status().Update(ctx, pod))
				_, err = reconciler.Reconcile(ctrl.Request{NamespacedName: key})
				require.NoError(t, err)
				require.Empty(t, events.bindings)
				require.NoError(t, cli.Get(ctx, key, binding))
				require.NotEqual(t, constant.PortBindingStatusReady, binding.Status.Status)
				tc.valid, tc.wantIP, tc.wantPort = true, "198.18.10.1", 38080
			}
			require.NoError(t, cli.Get(ctx, client.ObjectKey{Name: ln.Name, Namespace: ln.Namespace}, ln))
			if !tc.valid {
				require.Nil(t, ln.Spec.TargetGroup)
				return
			}
			require.NotNil(t, ln.Spec.TargetGroup)
			require.Equal(t, tc.wantIP, ln.Spec.TargetGroup.Backends[0].IP)
			require.Equal(t, tc.wantPort, ln.Spec.TargetGroup.Backends[0].Port)
			require.Equal(t, "backend", ln.Labels[netext.LabelKeyForSourceName])
			ln.Status.Status = netext.ListenerStatusSynced
			require.NoError(t, cli.Status().Update(ctx, ln))
			_, err = reconciler.Reconcile(ctrl.Request{NamespacedName: key})
			require.NoError(t, err)
			require.NoError(t, cli.Get(ctx, key, binding))
			require.Equal(t, constant.PortBindingStatusReady, binding.Status.Status)
		})
	}
}

type bindingWriteFailure struct{ client.Client }

// Update injects Listener write failures while preserving other client updates.
func (c bindingWriteFailure) Update(ctx context.Context, obj runtime.Object, opts ...client.UpdateOption) error {
	if _, ok := obj.(*netext.Listener); ok {
		return fmt.Errorf("injected listener update failure")
	}
	return c.Client.Update(ctx, obj, opts...)
}

func TestBindingPartialFailure(t *testing.T) {
	ctx := context.Background()
	item := &netext.PortBindingItem{PoolName: "pool", PoolNamespace: "default", PoolItemName: "item", Protocol: constant.ProtocolTCP, StartPort: 39000, RsStartPort: 8080, HostPort: true, PoolItemLoadBalancers: []*netext.IngressLoadBalancer{{LoadbalancerID: "lb"}}}
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "backend", Namespace: "default"}, Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "server", Ports: []corev1.ContainerPort{{ContainerPort: 8080, HostPort: 38080, Protocol: corev1.ProtocolTCP}}}}}, Status: corev1.PodStatus{HostIP: "198.18.10.1"}}
	binding := &netext.PortBinding{ObjectMeta: metav1.ObjectMeta{Name: "backend", Namespace: "default"}, Spec: netext.PortBindingSpec{PortBindingList: []*netext.PortBindingItem{item}}}
	binding.Status.PortBindingStatusList = []*netext.PortBindingStatusItem{{PoolName: "pool", PoolNamespace: "default", PoolItemName: "item", StartPort: 39000, Status: constant.PortBindingItemStatusInitializing}}
	pool := &netext.PortPool{ObjectMeta: metav1.ObjectMeta{Name: "pool", Namespace: "default"}}
	ln := &netext.Listener{ObjectMeta: metav1.ObjectMeta{Name: common.GetListenerNameWithProtocol("lb", constant.ProtocolTCP, 39000, 0), Namespace: "default"}}
	scheme := runtime.NewScheme()
	require.NoError(t, netext.AddToScheme(scheme))
	require.NoError(t, corev1.AddToScheme(scheme))
	cli := bindingWriteFailure{fake.NewFakeClientWithScheme(scheme, pod, binding, pool, ln)}
	handler := newPodPortBindingHandler(ctx, cli, record.NewFakeRecorder(20), pod, constant.CloudIBM)
	retry, err := handler.ensurePortBinding(binding)
	require.NoError(t, err)
	require.True(t, retry)
	require.Equal(t, constant.PortBindingStatusNotReady, binding.Status.Status)
	require.NoError(t, cli.Get(ctx, client.ObjectKey{Name: ln.Name, Namespace: ln.Namespace}, ln))
	require.Nil(t, ln.Spec.TargetGroup)
}

type bindingEventCapture struct {
	record.EventRecorder
	bindings []*netext.PortBinding
	messages []string
}

// Event captures configuration warnings with their actual event object.
func (r *bindingEventCapture) Event(object runtime.Object, eventtype, reason, message string) {
	if eventtype == corev1.EventTypeWarning && reason == ReasonPortBindingEnsureFailed && (strings.Contains(message, "/hostport") || strings.Contains(message, "spec.containers[].ports[].hostPort")) {
		r.bindings = append(r.bindings, object.(*netext.PortBinding).DeepCopy())
		r.messages = append(r.messages, message)
	}
	r.EventRecorder.Event(object, eventtype, reason, message)
}

func TestBindingHostPortProtocol(t *testing.T) {
	for _, tc := range []struct {
		name, cloud, protocol string
		wantPort              int
	}{
		{"ibm tcp", constant.CloudIBM, constant.ProtocolTCP, 38080},
		{"ibm udp", constant.CloudIBM, constant.ProtocolUDP, 38081},
		{"aliyun tcp", constant.CloudAliyun, constant.ProtocolTCP, 38080},
		{"aliyun udp", constant.CloudAliyun, constant.ProtocolUDP, 38081},
		{"aliyun tcp_ssl", constant.CloudAliyun, constant.ProtocolTCPSSL, 38080},
		{"aws tcp", constant.CloudAWS, constant.ProtocolTCP, 38081},
		{"aws udp", constant.CloudAWS, constant.ProtocolUDP, 38081},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pod := &corev1.Pod{
				Spec: corev1.PodSpec{Containers: []corev1.Container{{Ports: []corev1.ContainerPort{
					{ContainerPort: 8080, HostPort: 38081, Protocol: corev1.ProtocolUDP},
					{ContainerPort: 8080, HostPort: 38080, Protocol: corev1.ProtocolTCP},
				}}}},
				Status: corev1.PodStatus{HostIP: "198.18.10.1", PodIP: "198.18.20.1"},
			}
			handler := newPodPortBindingHandler(context.Background(), nil, nil, pod, tc.cloud)
			group := handler.generateTargetGroup(&netext.PortBinding{}, &netext.PortBindingItem{
				Protocol: tc.protocol, RsStartPort: 8080, HostPort: true,
			})
			require.NotNil(t, group)
			require.Equal(t, tc.protocol, group.TargetGroupProtocol)
			require.Equal(t, "198.18.10.1", group.Backends[0].IP)
			require.Equal(t, tc.wantPort, group.Backends[0].Port)
		})
	}
}

func TestPodGenTargetGroupEdgeCases(t *testing.T) {
	basePod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "p1", Namespace: "default"},
		Spec: corev1.PodSpec{Containers: []corev1.Container{{Ports: []corev1.ContainerPort{
			{ContainerPort: 8080, HostPort: 38080, Protocol: corev1.ProtocolTCP},
			{ContainerPort: 8081, HostPort: 0, Protocol: corev1.ProtocolTCP},
			{ContainerPort: 8082, HostPort: -1, Protocol: corev1.ProtocolTCP},
		}}}},
		Status: corev1.PodStatus{HostIP: "198.18.10.1", PodIP: "198.18.20.1"},
	}
	cases := []struct {
		name     string
		cloud    string
		pod      *corev1.Pod
		item     *netext.PortBindingItem
		wantNil  bool
		wantIP   string
		wantPort int
	}{
		{
			name:    "nil item",
			cloud:   constant.CloudIBM,
			pod:     basePod,
			item:    nil,
			wantNil: true,
		},
		{
			name:    "nil pod",
			cloud:   constant.CloudIBM,
			pod:     nil,
			item:    &netext.PortBindingItem{Protocol: constant.ProtocolTCP, RsStartPort: 8080},
			wantNil: true,
		},
		{
			name:     "aws hostPort zero keeps podIP and rsStartPort",
			cloud:    constant.CloudAWS,
			pod:      basePod,
			item:     &netext.PortBindingItem{Protocol: constant.ProtocolTCP, RsStartPort: 8081, HostPort: true},
			wantIP:   "198.18.20.1",
			wantPort: 8081,
		},
		{
			name:     "aws hostPort negative keeps first match",
			cloud:    constant.CloudAWS,
			pod:      basePod,
			item:     &netext.PortBindingItem{Protocol: constant.ProtocolTCP, RsStartPort: 8082, HostPort: true},
			wantIP:   "198.18.10.1",
			wantPort: -1,
		},
		{
			name:     "positive hostPort uses hostIP and hostPort",
			cloud:    constant.CloudIBM,
			pod:      basePod,
			item:     &netext.PortBindingItem{Protocol: constant.ProtocolTCP, RsStartPort: 8080, HostPort: true},
			wantIP:   "198.18.10.1",
			wantPort: 38080,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			handler := newPodPortBindingHandler(context.Background(), nil, record.NewFakeRecorder(4), tc.pod, tc.cloud)
			group := handler.generateTargetGroup(&netext.PortBinding{}, tc.item)
			if tc.wantNil {
				require.Nil(t, group)
				return
			}
			require.NotNil(t, group)
			require.Len(t, group.Backends, 1)
			require.Equal(t, tc.wantIP, group.Backends[0].IP)
			require.Equal(t, tc.wantPort, group.Backends[0].Port)
		})
	}
}
