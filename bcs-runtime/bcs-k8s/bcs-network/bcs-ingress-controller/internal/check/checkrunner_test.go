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

package check

import (
	"context"
	"testing"

	networkextensionv1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"
)

type fakeIntervalChecker struct {
	name string
}

func (f *fakeIntervalChecker) Run() {}

func TestCheckRunnerRegisterIntervals(t *testing.T) {
	ctx := context.Background()
	runner := NewCheckRunner(ctx)

	minChecker := &fakeIntervalChecker{name: "per-min"}
	hourChecker := &fakeIntervalChecker{name: "per-hour"}
	tenMinChecker := &fakeIntervalChecker{name: "per-10min"}

	runner.Register(minChecker, CheckPerMin).
		Register(hourChecker, CheckPer60Min).
		Register(tenMinChecker, CheckPer10Min)

	if len(runner.checkPerMin) != 1 || runner.checkPerMin[0] != minChecker {
		t.Fatalf("checkPerMin = %#v, want [%#v]", runner.checkPerMin, minChecker)
	}
	if len(runner.checkPer60Min) != 1 || runner.checkPer60Min[0] != hourChecker {
		t.Fatalf("checkPer60Min = %#v, want [%#v]", runner.checkPer60Min, hourChecker)
	}
	if len(runner.checkPer10Min) != 1 || runner.checkPer10Min[0] != tenMinChecker {
		t.Fatalf("checkPer10Min = %#v, want [%#v]", runner.checkPer10Min, tenMinChecker)
	}
}

func TestListenerMetricTargetGroups(t *testing.T) {
	full := &networkextensionv1.ListenerTargetGroup{Backends: []networkextensionv1.ListenerBackend{{IP: "127.0.0.1", Port: 38080}}}
	empty := &networkextensionv1.ListenerTargetGroup{}
	sni := &networkextensionv1.IngressListenerAttribute{SniSwitch: 1}
	disabled := &networkextensionv1.IngressListenerAttribute{}
	tests := []struct {
		name      string
		protocol  string
		attribute *networkextensionv1.IngressListenerAttribute
		parent    *networkextensionv1.ListenerTargetGroup
		rules     []*networkextensionv1.ListenerTargetGroup
		want      string
	}{
		{"sni all full", "TCP", sni, full, []*networkextensionv1.ListenerTargetGroup{full, full}, "normal"},
		{"sni no groups", "TCP", sni, nil, nil, "empty"},
		{"sni empty parent", "TCP", sni, empty, []*networkextensionv1.ListenerTargetGroup{full}, "empty"},
		{"sni nil rule without parent", "TCP", sni, nil, []*networkextensionv1.ListenerTargetGroup{nil}, "empty"},
		{"sni parent only", "TCP", sni, full, nil, "normal"},
		{"sni empty parent only", "TCP", sni, empty, nil, "empty"},
		{"tcp nil attribute", "TCP", nil, full, []*networkextensionv1.ListenerTargetGroup{empty}, "normal"},
		{"tcp no parent", "TCP", nil, nil, []*networkextensionv1.ListenerTargetGroup{full}, "empty"},
		{"tcp empty parent", "TCP", nil, empty, nil, "empty"},
		{"tcp sni disabled", "TCP", disabled, full, []*networkextensionv1.ListenerTargetGroup{empty}, "normal"},
		{"tcp disabled no parent", "TCP", disabled, nil, []*networkextensionv1.ListenerTargetGroup{full}, "empty"},
		{"udp ignores rules", "UDP", sni, full, []*networkextensionv1.ListenerTargetGroup{empty}, "normal"},
		{"udp no parent", "UDP", sni, nil, []*networkextensionv1.ListenerTargetGroup{full}, "empty"},
		{"http full rule", "HTTP", sni, empty, []*networkextensionv1.ListenerTargetGroup{full}, "normal"},
		{"http nil rule", "HTTP", sni, full, []*networkextensionv1.ListenerTargetGroup{nil}, "empty"},
		{"http no rules", "HTTP", nil, nil, nil, "normal"},
		{"https full rules", "HTTPS", sni, nil, []*networkextensionv1.ListenerTargetGroup{full, full}, "normal"},
		{"https empty rule", "HTTPS", sni, full, []*networkextensionv1.ListenerTargetGroup{full, empty}, "empty"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			listener := networkextensionv1.Listener{
				Spec: networkextensionv1.ListenerSpec{
					LoadbalancerID: "test-lb", Protocol: tt.protocol,
					ListenerAttribute: tt.attribute, TargetGroup: tt.parent,
				},
			}
			listener.Status.Status = networkextensionv1.ListenerStatusSynced
			for _, group := range tt.rules {
				listener.Spec.Rules = append(listener.Spec.Rules, networkextensionv1.ListenerRule{TargetGroup: group})
			}
			checker := NewListenerChecker(nil, nil)
			checker.setMetric(&networkextensionv1.ListenerList{Items: []networkextensionv1.Listener{listener}})
			defer checker.setMetric(&networkextensionv1.ListenerList{})
			key := buildKey("test-lb", tt.protocol, networkextensionv1.ListenerStatusSynced, tt.want)
			if len(checker.lastMetricMap) != 1 || checker.lastMetricMap[key] != 1 {
				t.Fatalf("metric counts = %#v, want {%q: 1}", checker.lastMetricMap, key)
			}
		})
	}
}
