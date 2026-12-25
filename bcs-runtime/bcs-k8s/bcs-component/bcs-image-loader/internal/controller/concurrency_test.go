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
 *
 */

package controller

import (
	"context"
	"os"
	"testing"

	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	tkexv1alpha1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-component/bcs-image-loader/api/v1alpha1"
)

// TestMain sets the package-level logger before running any test in this
// package, since it is normally only initialized inside Reconcile() via
// log.FromContext(ctx). Tests below call loadImage()/listClusterActivePods()
// directly without going through Reconcile(), so logger must be set here to
// avoid a nil LogSink panic.
func TestMain(m *testing.M) {
	logger = logr.Discard()
	os.Exit(m.Run())
}

func newTestScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	s := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(s); err != nil {
		t.Fatalf("failed to add client-go scheme: %v", err)
	}
	if err := tkexv1alpha1.AddToScheme(s); err != nil {
		t.Fatalf("failed to add tkex scheme: %v", err)
	}
	return s
}

func newManagedPod(name, namespace, node string, phase corev1.PodPhase, deleting bool,
	extraLabels map[string]string,
) *corev1.Pod {
	labels := map[string]string{
		ManagedByImageLoaderKey: ManagedByImageLoaderValue,
	}
	for k, v := range extraLabels {
		labels[k] = v
	}
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: namespace,
			Labels:    labels,
		},
		Spec: corev1.PodSpec{
			NodeName: node,
		},
		Status: corev1.PodStatus{
			Phase: phase,
		},
	}
	if deleting {
		now := metav1.Now()
		pod.DeletionTimestamp = &now
		pod.Finalizers = []string{"test.tkex.tencent.com/block-deletion"}
	}
	return pod
}

func newTestLoader(name string, images []string) *tkexv1alpha1.ImageLoader {
	return &tkexv1alpha1.ImageLoader{
		ObjectMeta: metav1.ObjectMeta{
			Name:        name,
			Namespace:   "default",
			Annotations: map[string]string{},
		},
		Spec: tkexv1alpha1.ImageLoaderSpec{
			Images:          images,
			ImagePullPolicy: corev1.PullAlways,
			JobTimeout:      600,
			BackoffLimit:    3,
		},
	}
}

// TestListClusterActivePods verifies that listClusterActivePods only counts
// active (non-terminal, non-terminating) image-loader pods, both in total and
// per node, regardless of which ImageLoader created them.
func TestListClusterActivePods(t *testing.T) {
	testScheme := newTestScheme(t)
	pods := []client.Object{
		newManagedPod("pod-running", "default", "node1", corev1.PodRunning, false, nil),
		newManagedPod("pod-pending", "default", "node1", corev1.PodPending, false, nil),
		newManagedPod("pod-succeeded", "default", "node1", corev1.PodSucceeded, false, nil),
		newManagedPod("pod-failed", "default", "node2", corev1.PodFailed, false, nil),
		newManagedPod("pod-deleting", "default", "node2", corev1.PodRunning, true, nil),
	}
	fakeClient := fake.NewClientBuilder().WithScheme(testScheme).WithObjects(pods...).Build()
	r := &ImageLoaderReconciler{Client: fakeClient}

	concurrency, err := r.listClusterActivePods(context.Background())
	if err != nil {
		t.Fatalf("listClusterActivePods() error = %v", err)
	}
	if concurrency.total != 2 {
		t.Fatalf("total = %d, want 2 (only running+pending pods counted)", concurrency.total)
	}
	if got := concurrency.perNode["node1"]; got != 2 {
		t.Fatalf("perNode[node1] = %d, want 2", got)
	}
	if got := concurrency.perNode["node2"]; got != 0 {
		t.Fatalf("perNode[node2] = %d, want 0 (failed/terminating pods excluded)", got)
	}
}

// TestLoadImage_Unlimited verifies that when both concurrency limits are 0
// (the default), loadImage creates a pod for every expected node and never
// reports throttling.
func TestLoadImage_Unlimited(t *testing.T) {
	testScheme := newTestScheme(t)
	fakeClient := fake.NewClientBuilder().WithScheme(testScheme).Build()
	r := &ImageLoaderReconciler{Client: fakeClient}

	loader := newTestLoader("test-loader", []string{"nginx:latest"})
	newStatus := &tkexv1alpha1.ImageLoaderStatus{Revision: "rev1"}
	basePod := newPod(loader, newStatus)
	basePod.Annotations[NodeNameKey] = "node1,node2"

	throttled, err := r.loadImage(context.Background(), loader, basePod, newStatus)
	if err != nil {
		t.Fatalf("loadImage() error = %v", err)
	}
	if throttled {
		t.Fatalf("throttled = true, want false when both limits are 0 (unlimited)")
	}

	podList := &corev1.PodList{}
	if err := fakeClient.List(context.Background(), podList, client.InNamespace("default"),
		client.MatchingLabels{ImageLoaderNameKey: "test-loader"}); err != nil {
		t.Fatalf("failed to list created pods: %v", err)
	}
	if len(podList.Items) != 2 {
		t.Fatalf("created pods = %d, want 2 (one per expected node)", len(podList.Items))
	}
}

// TestLoadImage_NodeLimitThrottles verifies that when MaxConcurrentPodsPerNode
// is reached on a node (counting pods from any ImageLoader), loadImage skips
// creating a new pod on that node, still creates pods on other nodes, and
// reports throttled=true so the caller requeues.
func TestLoadImage_NodeLimitThrottles(t *testing.T) {
	testScheme := newTestScheme(t)
	existing := newManagedPod("other-loader-node1", "default", "node1", corev1.PodRunning, false,
		map[string]string{ImageLoaderNameKey: "other-loader"})
	fakeClient := fake.NewClientBuilder().WithScheme(testScheme).WithObjects(existing).Build()
	r := &ImageLoaderReconciler{Client: fakeClient, MaxConcurrentPodsPerNode: 1}

	loader := newTestLoader("test-loader", []string{"nginx:latest"})
	newStatus := &tkexv1alpha1.ImageLoaderStatus{Revision: "rev1"}
	basePod := newPod(loader, newStatus)
	basePod.Annotations[NodeNameKey] = "node1,node2"

	throttled, err := r.loadImage(context.Background(), loader, basePod, newStatus)
	if err != nil {
		t.Fatalf("loadImage() error = %v", err)
	}
	if !throttled {
		t.Fatalf("throttled = false, want true when node concurrency limit is reached")
	}

	podList := &corev1.PodList{}
	if err := fakeClient.List(context.Background(), podList, client.InNamespace("default"),
		client.MatchingLabels{ImageLoaderNameKey: "test-loader"}); err != nil {
		t.Fatalf("failed to list created pods: %v", err)
	}
	nodes := make(map[string]bool)
	for i := range podList.Items {
		nodes[podList.Items[i].Spec.NodeName] = true
	}
	if len(podList.Items) != 1 || !nodes["node2"] {
		t.Fatalf("expected exactly one pod created on node2, got pods=%v", nodes)
	}
	if nodes["node1"] {
		t.Fatalf("pod should not have been created on node1 (over the per-node limit)")
	}
}

// TestLoadImage_ClusterLimitThrottles verifies that when MaxConcurrentPods
// (cluster-wide, across all ImageLoader objects) is reached, loadImage skips
// creating any new pod and reports throttled=true.
func TestLoadImage_ClusterLimitThrottles(t *testing.T) {
	testScheme := newTestScheme(t)
	existing := newManagedPod("other-loader-node0", "default", "node0", corev1.PodRunning, false,
		map[string]string{ImageLoaderNameKey: "other-loader"})
	fakeClient := fake.NewClientBuilder().WithScheme(testScheme).WithObjects(existing).Build()
	r := &ImageLoaderReconciler{Client: fakeClient, MaxConcurrentPods: 1}

	loader := newTestLoader("test-loader", []string{"nginx:latest"})
	newStatus := &tkexv1alpha1.ImageLoaderStatus{Revision: "rev1"}
	basePod := newPod(loader, newStatus)
	basePod.Annotations[NodeNameKey] = "node1,node2"

	throttled, err := r.loadImage(context.Background(), loader, basePod, newStatus)
	if err != nil {
		t.Fatalf("loadImage() error = %v", err)
	}
	if !throttled {
		t.Fatalf("throttled = false, want true when cluster concurrency limit is reached")
	}

	podList := &corev1.PodList{}
	if err := fakeClient.List(context.Background(), podList, client.InNamespace("default"),
		client.MatchingLabels{ImageLoaderNameKey: "test-loader"}); err != nil {
		t.Fatalf("failed to list created pods: %v", err)
	}
	if len(podList.Items) != 0 {
		t.Fatalf("created pods = %d, want 0 (cluster budget already exhausted)", len(podList.Items))
	}
}
