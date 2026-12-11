/*
 * Tencent is pleased to support the open source community by making Blueking Container Service available.
 * Copyright (C) 2019 THL A29 Limited, a Tencent company. All rights reserved.
 * Licensed under the MIT License (the "License");
 */

package aliyun

import (
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/constant"
	networkextensionv1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func testBaseListener(lbID, proto string, port int) *networkextensionv1.Listener {
	return &networkextensionv1.Listener{
		ObjectMeta: metav1.ObjectMeta{
			Namespace:  "default",
			Name:       "test-lsn",
			UID:        "uid-123",
			Finalizers: []string{constant.FinalizerNameBcsIngressController},
		},
		Spec: networkextensionv1.ListenerSpec{
			LoadbalancerID: lbID,
			Protocol:       proto,
			Port:           port,
			TargetGroup: &networkextensionv1.ListenerTargetGroup{
				Backends: []networkextensionv1.ListenerBackend{{IP: "10.0.0.1", Port: 8080, Weight: 100}},
			},
		},
	}
}
