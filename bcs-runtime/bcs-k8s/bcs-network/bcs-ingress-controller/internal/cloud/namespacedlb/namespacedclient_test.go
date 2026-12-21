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

package namespacedlb

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	k8scorev1 "k8s.io/api/core/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	k8smetav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	k8sfake "sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/constant"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/eventer"
	networkextensionv1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"
)

// TestAliyunCacheNamespace shares cache entries only for namespaces using the global client.
func TestAliyunCacheNamespace(t *testing.T) {
	lb := &NamespacedLB{
		defaultClient: &stubLB{id: "global"},
		exemptNamespaces: map[string]struct{}{
			"exempt": {},
		},
	}
	require.Equal(t, "region:nlb-test", cloud.LBCacheKey(constant.CloudAliyun, lb, "exempt", "region", "nlb-test"))
	require.Equal(t, "tenant/region:nlb-test", cloud.LBCacheKey(constant.CloudAliyun, lb, "tenant", "region", "nlb-test"))
	lb.defaultClient = nil
	require.Equal(t, "exempt/region:nlb-test", cloud.LBCacheKey(constant.CloudAliyun, lb, "exempt", "region", "nlb-test"))
}

// stubLB is a minimal cloud.LoadBalance whose only purpose is to be
// identity-comparable in tests; its methods are no-ops.
type stubLB struct{ id string }

func (s *stubLB) DescribeLoadBalancer(region, lbID, name, protocolLayer string) (
	*cloud.LoadBalanceObject, error) {
	return nil, nil
}

type describeSpy struct {
	stubLB
	calls int
}

func (s *describeSpy) DescribeLoadBalancer(region, lbID, name, layer string) (*cloud.LoadBalanceObject, error) {
	s.calls++
	return &cloud.LoadBalanceObject{}, nil
}

// TestConfigPollingRefresh checks source priority, config reload, and failed reload retention.
func TestConfigPollingRefresh(t *testing.T) {
	for _, tc := range []struct {
		name         string
		secret       bool
		factoryError bool
	}{
		{name: "refresh config"},
		{name: "secret stays preferred", secret: true},
		{name: "factory failure keeps old", factoryError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			config := makeConfig("ns-a", "valid-config-one")
			objects := []runtime.Object{config, makeConfig("ns-b", "valid-other")}
			if tc.secret {
				objects = append(objects, makeSecret("ns-a"))
			}
			cli := newTestClient(objects...)
			built := map[string]*describeSpy{}
			factoryCalls := 0
			factory := func(data map[string][]byte, _ client.Client, _ eventer.WatchEventInterface) (cloud.LoadBalance, error) {
				factoryCalls++
				id := string(data["ns"])
				if tc.factoryError && id == "valid-config-two" {
					return nil, errors.New("controlled factory failure")
				}
				spy := &describeSpy{}
				built[id] = spy
				return spy, nil
			}
			nc := newNamespacedLBForTest(cli, factory, nil, nil)
			for _, ns := range []string{"ns-a", "ns-b"} {
				_, err := nc.DescribeLoadBalancerWithNs(ns, "region", "lb", "", "")
				require.NoError(t, err)
			}
			old, other := nc.nsClientSet["ns-a"].(*describeSpy), nc.nsClientSet["ns-b"]
			oldVersion := nc.ncClientResourceVersionMap["ns-a"]
			require.NoError(t, cli.Get(context.Background(), client.ObjectKey{Namespace: "ns-a", Name: IDKeyConfigName}, config))
			config.Spec.Secret["ns"] = []byte("valid-config-two")
			require.NoError(t, cli.Update(context.Background(), config))
			require.NoError(t, cli.Get(context.Background(), client.ObjectKey{Namespace: "ns-a", Name: IDKeyConfigName}, config))
			nc.reloadNsClient()
			_, err := nc.DescribeLoadBalancerWithNs("ns-a", "region", "lb", "", "")
			require.NoError(t, err)
			require.Same(t, other, nc.nsClientSet["ns-b"], "other namespace changed")
			require.Equal(t, 1, built["valid-other"].calls, "other namespace called again")
			if tc.secret || tc.factoryError {
				require.Same(t, old, nc.nsClientSet["ns-a"], "old client not preserved")
				require.Equal(t, 2, old.calls, "old client not called")
				require.Equal(t, oldVersion, nc.ncClientResourceVersionMap["ns-a"], "old version not preserved")
				wantCalls := 3
				if tc.secret {
					wantCalls = 2
				}
				require.Equal(t, wantCalls, factoryCalls)
				return
			}
			require.Equal(t, 1, old.calls, "old client called after reload")
			require.NotNil(t, built["valid-config-two"], "new config client not built")
			require.Equal(t, 1, built["valid-config-two"].calls, "new config client not used")
			require.Equal(t, config.ResourceVersion, nc.ncClientResourceVersionMap["ns-a"])
			require.NotEqual(t, oldVersion, config.ResourceVersion, "config version did not change")
			require.Equal(t, 3, factoryCalls)
		})
	}
}
func (s *stubLB) DescribeLoadBalancerWithNs(ns, region, lbID, name, protocolLayer string) (
	*cloud.LoadBalanceObject, error) {
	return nil, nil
}
func (s *stubLB) IsNamespaced() bool { return false }
func (s *stubLB) EnsureListener(region string, li *networkextensionv1.Listener) (string, error) {
	return "", nil
}
func (s *stubLB) DeleteListener(region string, li *networkextensionv1.Listener) error { return nil }
func (s *stubLB) EnsureMultiListeners(region, lbID string, lis []*networkextensionv1.Listener) (
	map[string]cloud.Result, error) {
	return nil, nil
}
func (s *stubLB) DeleteMultiListeners(region, lbID string, lis []*networkextensionv1.Listener) error {
	return nil
}
func (s *stubLB) EnsureSegmentListener(region string, li *networkextensionv1.Listener) (string, error) {
	return "", nil
}
func (s *stubLB) EnsureMultiSegmentListeners(region, lbID string,
	lis []*networkextensionv1.Listener) (map[string]cloud.Result, error) {
	return nil, nil
}
func (s *stubLB) DeleteSegmentListener(region string, li *networkextensionv1.Listener) error {
	return nil
}
func (s *stubLB) DescribeBackendStatus(region, ns string, lbIDs []string) (
	map[string][]*cloud.BackendHealthStatus, error) {
	return nil, nil
}

// newTestClient returns a fake k8s client with the schemes NamespacedLB needs.
func newTestClient(objs ...runtime.Object) client.Client {
	scheme := runtime.NewScheme()
	scheme.AddKnownTypes(k8scorev1.SchemeGroupVersion, &k8scorev1.Secret{})
	scheme.AddKnownTypes(networkextensionv1.GroupVersion, &networkextensionv1.ControllerConfig{})
	return k8sfake.NewFakeClientWithScheme(scheme, objs...)
}

// spyLBFunc builds a newLBFunc that records how many times it was called and the
// namespaces it was asked about (via the credentials it received); every invocation
// returns a freshly-allocated stubLB so pointer identity distinguishes per-ns clients
// from the exempt defaultClient.
type spyLBFunc struct {
	calls  int
	err    error
	lastNs string
}

func (s *spyLBFunc) fn(data map[string][]byte, _ client.Client,
	_ eventer.WatchEventInterface) (cloud.LoadBalance, error) {
	s.calls++
	if v, ok := data["ns"]; ok {
		s.lastNs = string(v)
	}
	if s.err != nil {
		return nil, s.err
	}
	return &stubLB{id: "per-ns"}, nil
}

// newNamespacedLBForTest constructs a NamespacedLB without the background
// reload goroutine so tests have deterministic state.
func newNamespacedLBForTest(k8sCli client.Client,
	newLB func(map[string][]byte, client.Client, eventer.WatchEventInterface) (cloud.LoadBalance, error),
	defaultClient cloud.LoadBalance, exempt map[string]struct{}) *NamespacedLB {
	return &NamespacedLB{
		k8sClient:                  k8sCli,
		nsClientSet:                make(map[string]cloud.LoadBalance),
		ncClientResourceVersionMap: make(map[string]string),
		newLBFunc:                  newLB,
		defaultClient:              defaultClient,
		exemptNamespaces:           exempt,
	}
}

// makeSecret returns a k8s Secret carrying a per-ns marker so spyLBFunc can log which ns it saw.
func makeSecret(ns string) *k8scorev1.Secret {
	return &k8scorev1.Secret{
		ObjectMeta: k8smetav1.ObjectMeta{
			Name:            IDKeySecretName,
			Namespace:       ns,
			ResourceVersion: "1",
		},
		Data: map[string][]byte{"ns": []byte(ns)},
	}
}

// ---------- Tests ----------

// TestIsExempt verifies the exemption helper combines defaultClient and the set correctly.
func TestIsExempt(t *testing.T) {
	defaultLB := &stubLB{id: "default"}

	cases := []struct {
		name             string
		defaultClient    cloud.LoadBalance
		exemptNamespaces map[string]struct{}
		ns               string
		want             bool
	}{
		{"nil default client disables exemption", nil,
			map[string]struct{}{"bcs-system": {}}, "bcs-system", false},
		{"nil exempt map disables exemption", defaultLB, nil, "bcs-system", false},
		{"empty exempt map disables exemption", defaultLB,
			map[string]struct{}{}, "bcs-system", false},
		{"ns listed returns true", defaultLB,
			map[string]struct{}{"bcs-system": {}, "kube-system": {}}, "bcs-system", true},
		{"ns not listed returns false", defaultLB,
			map[string]struct{}{"bcs-system": {}}, "user-ns", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			nc := &NamespacedLB{
				defaultClient:    c.defaultClient,
				exemptNamespaces: c.exemptNamespaces,
			}
			if got := nc.isExempt(c.ns); got != c.want {
				t.Errorf("isExempt(%q) = %v, want %v", c.ns, got, c.want)
			}
		})
	}
}

// TestGetNsClient_ExemptReturnsDefault ensures exempt namespaces bypass k8sClient.Get
// entirely and always return the default (global-credentials) client.
func TestGetNsClientExempt(t *testing.T) {
	defaultLB := &stubLB{id: "default"}
	// No Secret / ControllerConfig exists for "bcs-system" so if the exempt path
	// failed to short-circuit, initNsClient would return a "not found" error.
	k8sCli := newTestClient()

	spy := &spyLBFunc{}
	nc := newNamespacedLBForTest(k8sCli, spy.fn, defaultLB,
		map[string]struct{}{"bcs-system": {}})

	got, err := nc.getNsClient("bcs-system")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != defaultLB {
		t.Errorf("got %+v, want defaultLB", got)
	}
	if _, cached := nc.nsClientSet["bcs-system"]; cached {
		t.Errorf("exempt namespace must not be cached in nsClientSet")
	}
	if spy.calls != 0 {
		t.Errorf("newLBFunc must not be invoked for exempt ns, got %d calls", spy.calls)
	}
}

// TestGetNsClient_NonExemptFetchesSecret ensures non-exempt namespaces still
// go through the per-namespace secret lookup and cache the resulting client.
func TestGetNsClientNonExempt(t *testing.T) {
	defaultLB := &stubLB{id: "default"}
	k8sCli := newTestClient(makeSecret("user-ns"))
	spy := &spyLBFunc{}

	nc := newNamespacedLBForTest(k8sCli, spy.fn, defaultLB,
		map[string]struct{}{"bcs-system": {}})

	got, err := nc.getNsClient("user-ns")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got == defaultLB {
		t.Errorf("non-exempt ns must NOT reuse defaultLB")
	}
	if spy.calls != 1 {
		t.Errorf("newLBFunc should be invoked exactly once, got %d", spy.calls)
	}
	if spy.lastNs != "user-ns" {
		t.Errorf("newLBFunc saw ns %q, want user-ns", spy.lastNs)
	}
	if _, cached := nc.nsClientSet["user-ns"]; !cached {
		t.Errorf("non-exempt ns should be cached after first lookup")
	}

	// second call should hit the cache and not invoke newLBFunc again
	if _, err = nc.getNsClient("user-ns"); err != nil {
		t.Fatalf("second call unexpected err: %v", err)
	}
	if spy.calls != 1 {
		t.Errorf("second call should hit cache; total calls want 1, got %d", spy.calls)
	}
}

// TestGetNsClient_NonExemptMissingSecretReturnsError confirms the pre-existing
// error behavior is preserved for non-exempt namespaces when no secret exists.
func TestGetNsClientMissingSecret(t *testing.T) {
	k8sCli := newTestClient()
	spy := &spyLBFunc{}
	nc := newNamespacedLBForTest(k8sCli, spy.fn, &stubLB{id: "default"},
		map[string]struct{}{"bcs-system": {}})

	_, err := nc.getNsClient("user-ns")
	if err == nil {
		t.Fatal("expected error when no secret/controllerconfig exists in non-exempt ns")
	}
	if !strings.Contains(err.Error(), "not found secret or controllerConfig") {
		t.Errorf("unexpected error message: %v", err)
	}
}

// TestGetNsClient_BackwardCompat ensures that constructing NamespacedLB without
// the new exemption configuration (nil defaults) preserves the original behavior.
func TestGetNsClient_BackwardCompat(t *testing.T) {
	k8sCli := newTestClient(makeSecret("ns1"))
	spy := &spyLBFunc{}

	// defaultClient and exemptNamespaces both nil -> every call goes through per-ns path
	nc := newNamespacedLBForTest(k8sCli, spy.fn, nil, nil)

	got, err := nc.getNsClient("ns1")
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if got == nil {
		t.Fatal("expected non-nil client")
	}
	if spy.calls != 1 {
		t.Errorf("newLBFunc should still be invoked exactly once, got %d", spy.calls)
	}

	// even if the caller happens to ask for a ns named "bcs-system", with no
	// exempt set configured, we still go through the normal path (and thus fail).
	_, err = nc.getNsClient("bcs-system")
	if err == nil {
		t.Errorf("without exemption configured, bcs-system should hit the normal path " +
			"and fail because its secret is missing; got nil err")
	}
}

// TestReloadNsClient_SkipsExempt confirms that exempt namespaces that somehow
// ended up in nsClientSet are skipped by reloadNsClient (defensive behavior);
// more importantly, no reload happens for exempt ns when the cache is empty.
func TestReloadNsClient_SkipsExempt(t *testing.T) {
	defaultLB := &stubLB{id: "default"}
	// secret exists for user-ns but NOT for bcs-system; if reload tried to read
	// bcs-system's secret it would log an error (and leave the cached entry
	// untouched). We assert spy.calls does not increase for the exempt ns.
	k8sCli := newTestClient(makeSecret("user-ns"))
	spy := &spyLBFunc{}

	nc := newNamespacedLBForTest(k8sCli, spy.fn, defaultLB,
		map[string]struct{}{"bcs-system": {}})

	// prime nsClientSet with a user-ns entry (normal path) so reload has work to do
	if _, err := nc.getNsClient("user-ns"); err != nil {
		t.Fatalf("priming user-ns failed: %v", err)
	}
	spyCallsAfterPrime := spy.calls

	// defensively insert an entry for bcs-system directly; reload must skip it
	nc.nsClientSet["bcs-system"] = defaultLB

	nc.reloadNsClient()

	// Same resource version -> user-ns should NOT trigger a rebuild,
	// and bcs-system must be skipped entirely.
	if spy.calls != spyCallsAfterPrime {
		t.Errorf("reloadNsClient triggered unexpected newLBFunc calls: before=%d after=%d",
			spyCallsAfterPrime, spy.calls)
	}
	// The defensive entry should remain pointing to defaultLB (untouched).
	if nc.nsClientSet["bcs-system"] != defaultLB {
		t.Errorf("bcs-system entry was mutated by reloadNsClient")
	}
}

// TestNewNamespacedLB_SignatureAcceptsNil smoke-tests that the new constructor
// signature accepts nil defaultClient and nil exempt set without panicking,
// and that the background goroutine is cancellable via ctx.
func TestNewNamespacedLBNilParams(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	k8sCli := newTestClient()
	nc := NewNamespacedLB(ctx, k8sCli, nil,
		func(map[string][]byte, client.Client,
			eventer.WatchEventInterface) (cloud.LoadBalance, error) {
			return &stubLB{id: "per-ns"}, nil
		}, nil, nil)
	if nc == nil {
		t.Fatal("NewNamespacedLB returned nil")
	}
	if nc.isExempt("whatever") {
		t.Errorf("isExempt should be false when defaults are nil")
	}
}

// makeConfig returns a ControllerConfig carrying a per-ns marker in Spec.Secret.
func makeConfig(ns, marker string) *networkextensionv1.ControllerConfig {
	return &networkextensionv1.ControllerConfig{
		ObjectMeta: k8smetav1.ObjectMeta{
			Name:            IDKeyConfigName,
			Namespace:       ns,
			ResourceVersion: "1",
		},
		Spec: networkextensionv1.ControllerConfigSpec{
			Secret: map[string][]byte{"ns": []byte(marker)},
		},
	}
}

// TestGetNsClientConfigOnly verifies a namespace holding only a ControllerConfig
// builds its client from Spec.Secret and caches it.
func TestGetNsClientConfigOnly(t *testing.T) {
	spy := &spyLBFunc{}
	nc := newNamespacedLBForTest(newTestClient(makeConfig("ns-a", "from-config")), spy.fn, nil, nil)

	got, err := nc.getNsClient("ns-a")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if spy.calls != 1 || spy.lastNs != "from-config" {
		t.Errorf("want 1 call with from-config, got calls=%d lastNs=%q", spy.calls, spy.lastNs)
	}
	if nc.nsClientSet["ns-a"] != got {
		t.Errorf("client should be cached after first lookup")
	}
	if _, err = nc.getNsClient("ns-a"); err != nil || spy.calls != 1 {
		t.Errorf("second call should hit cache, err=%v calls=%d", err, spy.calls)
	}
}

// TestGetNsClientSecretOverConfig verifies the Secret wins when both sources exist,
// and that two namespaces get independent clients built from their own credentials.
func TestGetNsClientSecretOverConfig(t *testing.T) {
	spy := &spyLBFunc{}
	nc := newNamespacedLBForTest(newTestClient(
		makeSecret("ns-a"), makeConfig("ns-a", "from-config"), makeSecret("ns-b")), spy.fn, nil, nil)

	a, err := nc.getNsClient("ns-a")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if spy.lastNs != "ns-a" {
		t.Errorf("secret must take precedence over config, newLBFunc saw %q", spy.lastNs)
	}
	b, err := nc.getNsClient("ns-b")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if spy.lastNs != "ns-b" || spy.calls != 2 {
		t.Errorf("want ns-b with 2 calls, got lastNs=%q calls=%d", spy.lastNs, spy.calls)
	}
	if a == b {
		t.Errorf("distinct namespaces must get distinct clients")
	}
}

// TestGetNsClientInitErrorNotCached verifies a failed client construction is not cached,
// so the next call re-evaluates the source instead of reusing a stale failure.
func TestGetNsClientInitErrorNotCached(t *testing.T) {
	spy := &spyLBFunc{err: errors.New("iam rejected")}
	nc := newNamespacedLBForTest(newTestClient(makeSecret("ns-d")), spy.fn, nil, nil)

	for i := 1; i <= 2; i++ {
		if got, err := nc.getNsClient("ns-d"); err == nil || got != nil {
			t.Fatalf("call %d: want error and nil client, got client=%v err=%v", i, got, err)
		}
		if spy.calls != i {
			t.Errorf("call %d: want %d construct attempts, got %d", i, i, spy.calls)
		}
		if _, cached := nc.nsClientSet["ns-d"]; cached {
			t.Errorf("call %d: failed construction must not be cached", i)
		}
	}
}

// failingGetClient injects a non-NotFound error for Get on the chosen object type.
type failingGetClient struct {
	client.Client
	failSecret bool
}

func (f *failingGetClient) Get(ctx context.Context, key client.ObjectKey, obj runtime.Object) error {
	_, isSecret := obj.(*k8scorev1.Secret)
	if isSecret == f.failSecret {
		return k8serrors.NewInternalError(errors.New("injected read failure"))
	}
	return f.Client.Get(ctx, key, obj)
}

// TestGetNsSecretReadError verifies a non-NotFound read error fails safely: no client is
// constructed, no other source is used as a substitute, and nothing is cached.
func TestGetNsSecretReadError(t *testing.T) {
	cases := []struct {
		name       string
		failSecret bool
		wantErr    string
	}{
		{"secret read fails", true, "get secret"},
		{"secret exists but controller config read fails", false, "get controller config"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			spy := &spyLBFunc{}
			// the config exists too, so a wrong fallback to it would build a client
			cli := &failingGetClient{
				Client:     newTestClient(makeSecret("ns-d"), makeConfig("ns-d", "from-config")),
				failSecret: c.failSecret,
			}
			nc := newNamespacedLBForTest(cli, spy.fn, nil, nil)

			if _, err := nc.getNsClient("ns-d"); err == nil || !strings.Contains(err.Error(), c.wantErr) {
				t.Fatalf("want error containing %q, got %v", c.wantErr, err)
			}
			if spy.calls != 0 {
				t.Errorf("newLBFunc must not be invoked on read error, got %d calls", spy.calls)
			}
			if _, cached := nc.nsClientSet["ns-d"]; cached {
				t.Errorf("read error must not cache a client")
			}
		})
	}
}

// TestReloadSecretSources covers the shared polling lifecycle without Secret event eviction.
func TestReloadSecretSources(t *testing.T) {
	for _, action := range []string{"update", "fallback", "same version", "missing", "secret read error", "config read error", "factory error", "restore priority"} {
		t.Run(action, func(t *testing.T) {
			secret, config := makeSecret("ns-a"), makeConfig("ns-a", "config")
			config.ResourceVersion = "9"
			cli := newTestClient(secret, config, makeSecret("ns-b"))
			spy := &spyLBFunc{}
			nc := newNamespacedLBForTest(cli, spy.fn, nil, nil)
			old, err := nc.getNsClient("ns-a")
			require.NoError(t, err)
			other, err := nc.getNsClient("ns-b")
			require.NoError(t, err)
			switch action {
			case "fallback", "restore priority":
				require.NoError(t, cli.Delete(context.Background(), secret))
			case "same version":
			case "missing":
				require.NoError(t, cli.Delete(context.Background(), secret))
				require.NoError(t, cli.Delete(context.Background(), config))
			case "secret read error":
				nc.k8sClient = &failingGetClient{Client: cli, failSecret: true}
			case "config read error":
				nc.k8sClient = &failingGetClient{Client: cli, failSecret: false}
			default:
				require.NoError(t, cli.Get(context.Background(), client.ObjectKey{Namespace: "ns-a", Name: IDKeySecretName}, secret))
				secret.Data["ns"] = []byte("updated")
				require.NoError(t, cli.Update(context.Background(), secret))
				if action == "factory error" {
					spy.err = errors.New("controlled initialization failure")
				}
			}
			nc.reloadNsClient()
			require.Same(t, other, nc.nsClientSet["ns-b"])
			require.Equal(t, "1", nc.ncClientResourceVersionMap["ns-b"])
			switch action {
			case "update":
				require.NotSame(t, old, nc.nsClientSet["ns-a"])
				require.Equal(t, secret.ResourceVersion, nc.ncClientResourceVersionMap["ns-a"])
				require.Equal(t, "updated", spy.lastNs)
				require.Equal(t, 3, spy.calls)
			case "fallback", "restore priority":
				require.NotSame(t, old, nc.nsClientSet["ns-a"])
				require.Equal(t, "9", nc.ncClientResourceVersionMap["ns-a"])
				require.Equal(t, "config", spy.lastNs)
				require.Equal(t, 3, spy.calls)
				if action == "restore priority" {
					fallback := nc.nsClientSet["ns-a"]
					secret.ResourceVersion = ""
					secret.Data["ns"] = []byte("restored")
					require.NoError(t, cli.Create(context.Background(), secret))
					nc.reloadNsClient()
					require.NotSame(t, fallback, nc.nsClientSet["ns-a"])
					require.Equal(t, secret.ResourceVersion, nc.ncClientResourceVersionMap["ns-a"])
					require.Equal(t, "restored", spy.lastNs)
					require.Equal(t, 4, spy.calls)
				}
			default:
				require.Same(t, old, nc.nsClientSet["ns-a"])
				require.Equal(t, "1", nc.ncClientResourceVersionMap["ns-a"])
				calls := 2
				if action == "factory error" {
					calls = 3
				}
				require.Equal(t, calls, spy.calls)
			}
		})
	}
}

// TestColdCredentialRecovery retries the same uncached client after source recovery.
func TestColdCredentialRecovery(t *testing.T) {
	for _, source := range []string{"secret", "config"} {
		t.Run(source, func(t *testing.T) {
			cli := newTestClient()
			spy := &spyLBFunc{}
			nc := newNamespacedLBForTest(cli, spy.fn, nil, nil)
			got, err := nc.getNsClient("ns-a")
			require.Error(t, err)
			require.Nil(t, got)
			require.Empty(t, nc.nsClientSet)
			require.Empty(t, nc.ncClientResourceVersionMap)
			require.Zero(t, spy.calls)
			if source == "secret" {
				secret := makeSecret("ns-a")
				secret.ResourceVersion = ""
				require.NoError(t, cli.Create(context.Background(), secret))
			} else {
				config := makeConfig("ns-a", "config")
				config.ResourceVersion = ""
				require.NoError(t, cli.Create(context.Background(), config))
			}
			got, err = nc.getNsClient("ns-a")
			require.NoError(t, err)
			require.Same(t, got, nc.nsClientSet["ns-a"])
			require.Equal(t, "1", nc.ncClientResourceVersionMap["ns-a"])
			require.Equal(t, 1, spy.calls)
		})
	}
}

type cleanupSpy struct {
	describeSpy
	cleanupCalls int
}

func (s *cleanupSpy) DescribeCleanupLB(region, lbID, name, protocolLayer string) (*cloud.LoadBalanceObject, error) {
	s.cleanupCalls++
	return &cloud.LoadBalanceObject{LbID: "cleanup-" + lbID}, nil
}

// TestDescribeCleanupLBWithNs verifies CleanupDescriber delegation and DescribeLoadBalancer fallback.
func TestDescribeCleanupLBWithNs(t *testing.T) {
	cases := []struct {
		name             string
		implementsClean  bool
		wantCleanupCalls int
		wantDescribeCall int
		wantID           string
	}{
		{
			name:             "implements CleanupDescriber",
			implementsClean:  true,
			wantCleanupCalls: 1,
			wantDescribeCall: 0,
			wantID:           "cleanup-lb-1",
		},
		{
			name:             "falls back to DescribeLoadBalancer",
			implementsClean:  false,
			wantCleanupCalls: 0,
			wantDescribeCall: 1,
			wantID:           "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cli := newTestClient(makeSecret("ns-a"))
			var cleanSpy *cleanupSpy
			var descSpy *describeSpy
			factory := func(_ map[string][]byte, _ client.Client, _ eventer.WatchEventInterface) (cloud.LoadBalance, error) {
				if tc.implementsClean {
					cleanSpy = &cleanupSpy{}
					return cleanSpy, nil
				}
				descSpy = &describeSpy{}
				return descSpy, nil
			}
			nc := newNamespacedLBForTest(cli, factory, nil, nil)
			obj, err := nc.DescribeCleanupLBWithNs("ns-a", "us-south", "lb-1", "", "")
			require.NoError(t, err)
			require.NotNil(t, obj)
			require.Equal(t, tc.wantID, obj.LbID)
			if tc.implementsClean {
				require.Equal(t, tc.wantCleanupCalls, cleanSpy.cleanupCalls)
				require.Equal(t, tc.wantDescribeCall, cleanSpy.calls)
			} else {
				require.Equal(t, tc.wantDescribeCall, descSpy.calls)
			}
		})
	}
}
