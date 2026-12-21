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
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"

	"github.com/IBM/go-sdk-core/v5/core"

	"github.com/Tencent/bk-bcs/bcs-common/common/blog"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/constant"
	networkextensionv1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"
)

const (
	statusActive        = "active"
	statusFailed        = "failed"
	statusDeletePending = "delete_pending"
)

// Sentinel errors; their texts are distinct prefixes for error classification.
var errPending error = &cloud.PendingError{Message: "ibm resource pending"}

var (
	errRegion          = errors.New("ibm region error")
	errAuth            = errors.New("ibm auth failed")
	errQuota           = errors.New("ibm quota exceeded")
	errRead            = errors.New("ibm read failed")
	errUnsupportedType = fmt.Errorf("ibm %w", cloud.ErrLoadbalancerUnsupportedType)
	errAmbiguousName   = errors.New("ibm loadbalancer name ambiguous")
	errWrite           = errors.New("ibm write failed")
	errConflict        = errors.New("ibm resource conflict")
	errRateLimited     = errors.New("ibm rate limited")
	errRejected        = errors.New("ibm listener rejected")
)

func failSentinel(op string) error {
	if strings.HasPrefix(op, "Create") || strings.HasPrefix(op, "Update") || strings.HasPrefix(op, "Delete") {
		return errWrite
	}
	return errRead
}

// classify maps SDK failures to authentication, quota, conflict, rate-limit or operation errors.
// Only status, quota error code and summary are kept; headers and bodies are never included.
func classify(op, region, vpcHost string, err error) error {
	if err == nil {
		return nil
	}
	var hp *core.HTTPProblem
	if errors.As(err, &hp) {
		return classifyHTTP(op, region, hp)
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) && dnsErr.Name == vpcHost {
		return fmt.Errorf("%w: endpoint host %s of region %s cannot be resolved", errRegion, vpcHost, region)
	}
	return fmt.Errorf("%w: op=%s region=%s status=0: %s", failSentinel(op), op, region, err.Error())
}

// classifySDKResponse distinguishes a VPC 404 from an IAM token error carrying the same HTTP status.
func classifySDKResponse(op, region, host string, status int, err error) (vpcNotFound bool, classifiedErr error) {
	classifiedErr = classify(op, region, host, err)
	var hp *core.HTTPProblem
	isTokenErr := errors.As(err, &hp) && hp.OperationID == "get_token"
	return status == http.StatusNotFound && !errors.Is(classifiedErr, errAuth) && !isTokenErr, classifiedErr
}

func isIAMAuthStatus(opID string, status int) bool {
	if opID != "get_token" {
		return false
	}
	return status == http.StatusBadRequest || status == http.StatusUnauthorized ||
		status == http.StatusForbidden || status == http.StatusNotFound
}

func overQuotaCode(hp *core.HTTPProblem) (string, bool) {
	if hp.Response == nil {
		return "", false
	}
	body, _ := hp.Response.Result.(map[string]interface{})
	items, _ := body["errors"].([]interface{})
	if len(items) == 0 {
		return "", false
	}
	first, _ := items[0].(map[string]interface{})
	code, _ := first["code"].(string)
	return code, strings.HasSuffix(code, "_over_quota")
}

func classifyHTTP(op, region string, hp *core.HTTPProblem) error {
	status := 0
	if hp.Response != nil {
		status = hp.Response.StatusCode
	}
	if status == http.StatusForbidden && hp.OperationID != "get_token" {
		if code, ok := overQuotaCode(hp); ok {
			return fmt.Errorf("%w: op=%s region=%s status=%d code=%s: %s", errQuota, op, region,
				status, code, hp.Summary)
		}
	}
	sentinel := failSentinel(op)
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		sentinel = errAuth
	case http.StatusConflict:
		sentinel = errConflict
	case http.StatusTooManyRequests:
		sentinel = errRateLimited
	}
	// IBM IAM returns 400/401/403 as well as 404 (BXNIM0415E: Provided API key could not be found) on auth failures.
	if isIAMAuthStatus(hp.OperationID, status) {
		sentinel = errAuth
	}
	return fmt.Errorf("%w: op=%s region=%s status=%d: %s", sentinel, op, region, status, hp.Summary)
}

func pending(format string, args ...interface{}) error {
	return fmt.Errorf("%w: %s", errPending, fmt.Sprintf(format, args...))
}

func checkStatus(kind, id string, status *string) error {
	switch st := core.StringNilMapper(status); st {
	case statusActive:
		return nil
	case statusFailed:
		return fmt.Errorf("%w: %s %s is %s", errConflict, kind, id, st)
	default:
		return pending("read %s %s provisioning_status=%q", kind, id, st)
	}
}

func rejectedField(field, why string) error {
	return fmt.Errorf("%w: field %s %s", errRejected, field, why)
}

func wrapListenerErr(ln *networkextensionv1.Listener, op string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("listener %s/%s op=%s: %w", ln.Namespace, ln.Name, op, err)
}

func logQuotaRef(op, region, target string) {
	if op == opCreatePool || op == opCreateListener || op == opCreateMember {
		blog.Infof("IBM quota reference op=%s region=%s target=%s: ALB defaults %d listeners/%d pools; "+
			"%d members/pool; check account quota", op, region, target,
			constant.IBMDefaultListenerQuota, constant.IBMDefaultPoolQuota, constant.IBMDefaultMemberQuota)
	}
}
