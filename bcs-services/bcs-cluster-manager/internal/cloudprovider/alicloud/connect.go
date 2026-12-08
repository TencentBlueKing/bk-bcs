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

package alicloud

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"time"

	clientset "k8s.io/apiextensions-apiserver/pkg/client/clientset/clientset"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
)

// checkKubernetesAccess uses the same CRD read as Tencent Cloud connectivity checks.
func checkKubernetesAccess(config string) error {
	parsed, err := clientcmd.Load([]byte(config))
	if err != nil {
		return errors.New("alicloud invalid cluster kubeconfig")
	}
	for _, auth := range parsed.AuthInfos {
		if auth == nil || auth.Exec != nil || auth.AuthProvider != nil || auth.TokenFile != "" ||
			auth.ClientCertificate != "" || auth.ClientKey != "" || auth.Impersonate != "" {
			return errors.New("alicloud unsupported kubeconfig authentication")
		}
	}
	for _, cluster := range parsed.Clusters {
		if cluster == nil || cluster.CertificateAuthority != "" || cluster.ProxyURL != "" ||
			cluster.InsecureSkipTLSVerify || cluster.TLSServerName != "" {
			return errors.New("alicloud unsupported kubeconfig endpoint")
		}
		endpoint, parseErr := url.Parse(cluster.Server)
		if parseErr != nil || endpoint.Scheme != "https" || endpoint.Hostname() == "" || endpoint.User != nil ||
			endpoint.RawQuery != "" || endpoint.Fragment != "" {
			return errors.New("alicloud invalid kubeconfig endpoint")
		}
	}
	restConfig, err := clientcmd.NewDefaultClientConfig(*parsed, &clientcmd.ConfigOverrides{}).ClientConfig()
	if err != nil {
		return errors.New("alicloud invalid cluster kubeconfig")
	}
	restConfig.Timeout = 15 * time.Second
	httpClient, err := rest.HTTPClientFor(restConfig)
	if err != nil {
		return errors.New("alicloud invalid cluster kubeconfig")
	}
	// Do not send cloud-issued credentials to a redirected endpoint.
	httpClient.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	client, err := clientset.NewForConfigAndClient(restConfig, httpClient)
	if err != nil {
		return errors.New("alicloud invalid cluster kubeconfig")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	_, err = client.ApiextensionsV1().CustomResourceDefinitions().List(ctx, metav1.ListOptions{Limit: 1})
	if apierrors.IsUnauthorized(err) {
		return errors.New("alicloud Kubernetes authentication failed")
	}
	if apierrors.IsForbidden(err) {
		return errors.New("alicloud Kubernetes permission denied when listing CRDs")
	}
	if err != nil {
		return errors.New("alicloud Kubernetes API connection failed; check endpoint, TLS and network connectivity")
	}
	return nil
}
