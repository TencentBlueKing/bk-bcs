/*
 * Tencent is pleased to support the open source community by making Blueking Container Service available.
 * Copyright (C) 2019 THL A29 Limited, a Tencent company. All rights reserved.
 * Licensed under the MIT License (the "License");
 */

package aliyun

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Tencent/bk-bcs/bcs-common/common/blog"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud"
	networkextensionv1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"
	nlbsdk "github.com/alibabacloud-go/nlb-20220430/v4/client"
	"github.com/alibabacloud-go/tea/dara"
	"github.com/alibabacloud-go/tea/tea"
)

// Shared NLB tag, pagination, and batch member operation constants.
const (
	// nlbTagKeyListenerUID links cloud NLB listeners and server groups back to the owning K8s UID.
	nlbTagKeyListenerUID = "bkbcs.tencent.com/listener-uid"
	nlbGroupNamePrefix   = "bcs-"
	nlbServerGroupTypeIP = "Ip"
	nlbPageSize          = int32(100)
	// NLB member APIs accept at most 200 backend entries per request.
	nlbMemberBatch  = 200
	aliyunRunning   = "Running"
	aliyunDeleting  = "Deleting"
	aliyunAvailable = "Available"

	nlbActionCreateServerGroup = "CreateServerGroup"
	nlbActionUpdateGroup       = "UpdateServerGroupAttribute"
	nlbActionDeleteServerGroup = "DeleteServerGroup"
	nlbActionAddServers        = "AddServersToServerGroup"
	nlbActionRemoveServers     = "RemoveServersFromServerGroup"
	nlbActionUpdateServers     = "UpdateServerGroupServersAttribute"
	nlbActionCreateListener    = "CreateListener"
	nlbActionUpdateListener    = "UpdateListenerAttribute"
	nlbActionDeleteListener    = "DeleteListener"
)

// nlbServer represents a backend read from ListServerGroupServers. Only ALB sets Remote.
type nlbServer struct {
	IP     string
	Port   int
	Weight int
	Status string
	Remote bool
}

// memberKey uniquely identifies an IP backend endpoint by (IP, Port).
type memberKey struct {
	ip   string
	port int
}

// serverGroupName returns a deterministic Aliyun ServerGroup name scoped to listener UID, role, and protocol.
// Using a SHA-256 prefix keeps names within Aliyun's 128-char limit and avoids cross-cluster collisions.
func serverGroupName(uid, scope, protocol string) string {
	sum := sha256.Sum256([]byte(uid + "|" + scope + "|" + strings.ToLower(protocol)))
	return nlbGroupNamePrefix + hex.EncodeToString(sum[:8]) + "-" + strings.ToLower(protocol)
}

// diffMembers computes add, weight-update, and remove sets between desired and cloud server members.
func diffMembers(want []networkextensionv1.ListenerBackend, have []*nlbServer) (add, update, remove []nlbServer) {
	haveBy := make(map[memberKey]*nlbServer, len(have))
	for _, s := range have {
		haveBy[memberKey{s.IP, s.Port}] = s
	}
	wantKeys := make(map[memberKey]bool, len(want))
	for _, b := range want {
		key := memberKey{b.IP, b.Port}
		if wantKeys[key] {
			continue
		}
		wantKeys[key] = true
		switch s := haveBy[key]; {
		case s == nil:
			add = append(add, nlbServer{IP: b.IP, Port: b.Port, Weight: b.Weight})
		case s.Weight != b.Weight:
			update = append(update, nlbServer{IP: b.IP, Port: b.Port, Weight: b.Weight})
		}
	}
	removed := make(map[memberKey]bool, len(have))
	for _, s := range have {
		key := memberKey{s.IP, s.Port}
		if !wantKeys[key] && !removed[key] {
			removed[key] = true
			remove = append(remove, nlbServer{IP: s.IP, Port: s.Port})
		}
	}
	return add, update, remove
}

// syncMemberChunks reconciles server group backends in bounded batches.
// It returns nil only when all existing members are available and match want with zero pending writes.
func syncMemberChunks(owner, sgID string, want []networkextensionv1.ListenerBackend,
	listFn func(string) ([]*nlbServer, error),
	writeFn func(action, sgID string, batch []nlbServer) error,
	updateLimit int, remote map[memberKey]bool) error {
	servers, err := listFn(sgID)
	if err != nil {
		return wrapTransientErr(err)
	}
	// Wait for in-flight Add/Remove/Update jobs before issuing further member changes.
	target := owner + "/" + sgID
	for _, server := range servers {
		if server.Status != aliyunAvailable {
			return pendingErr("SyncMembers", target, server.Status)
		}
	}
	if replaced := albChangedRemote(servers, remote); len(replaced) != 0 {
		// ALB can change RemoteIpEnabled only on Add. Wait for removal readback first.
		if err := writeMemberSteps(sgID, nil, nil, replaced, updateLimit, writeFn); err != nil {
			return wrapTransientErr(err)
		}
		return pendingErr("SyncMembers", target, "removing members with changed remote IP state")
	}
	add, update, remove := diffMembers(want, servers)
	if len(add)+len(update)+len(remove) == 0 {
		return nil
	}
	for i := range add {
		add[i].Remote = remote[memberKey{add[i].IP, add[i].Port}]
	}
	if err := writeMemberSteps(sgID, add, update, remove, updateLimit, writeFn); err != nil {
		return wrapTransientErr(err)
	}
	return pendingErr("SyncMembers", target, "updating")
}

// albChangedRemote identifies retained ALB members whose remote flag requires replacement.
// A missing desired entry leaves removal to the ordinary membership diff.
func albChangedRemote(actual []*nlbServer, wanted map[memberKey]bool) []nlbServer {
	if len(wanted) == 0 {
		return nil
	}
	var replaced []nlbServer
	for _, server := range actual {
		if remote, remains := wanted[memberKey{server.IP, server.Port}]; remains && remote != server.Remote {
			replaced = append(replaced, *server)
		}
	}
	return replaced
}

// writeMemberSteps applies Add, Update, and Remove operations in API-bounded chunks.
func writeMemberSteps(sgID string, add, update, remove []nlbServer, updateLimit int,
	writeFn func(action, sgID string, batch []nlbServer) error) error {
	steps := []struct {
		action string
		items  []nlbServer
		limit  int
	}{
		{nlbActionAddServers, add, nlbMemberBatch},
		{nlbActionUpdateServers, update, updateLimit},
		{nlbActionRemoveServers, remove, nlbMemberBatch},
	}
	for _, step := range steps {
		if err := applyMemberBatches(step.items, step.limit, func(b []nlbServer) error {
			return writeFn(step.action, sgID, b)
		}); err != nil {
			return err
		}
	}
	return nil
}

// applyMemberBatches splits items into slices of at most batchSize and invokes fn on each slice.
func applyMemberBatches(items []nlbServer, batchSize int, fn func([]nlbServer) error) error {
	for start := 0; start < len(items); start += batchSize {
		end := start + batchSize
		if end > len(items) {
			end = len(items)
		}
		if err := fn(items[start:end]); err != nil {
			return err
		}
	}
	return nil
}

// mapServerItems converts internal nlbServer entries into SDK request server structs.
func mapServerItems[T any](servers []nlbServer, fn func(nlbServer) T) []T {
	items := make([]T, 0, len(servers))
	for _, s := range servers {
		items = append(items, fn(s))
	}
	return items
}

// execMemberWrite executes a member mutation call and extracts its asynchronous JobId.
func execMemberWrite[Resp any](call func() (Resp, error), getJob func(Resp) *string) (string, error) {
	response, err := call()
	if err != nil {
		return "", err
	}
	return dara.StringValue(getJob(response)), nil
}

// pageNLB iterates through NextToken-paginated NLB read APIs with rate limiting and metric reporting.
func pageNLB[Resp any](a *aliyun, region, action, errCtx string,
	call func(*nlbsdk.Client, string) (Resp, error), consume func(Resp) string) error {
	if err := pageSDK(a, region, "NLB", action, a.nlbClient, call, consume); err != nil {
		return fmt.Errorf("%s: %w", errCtx, err)
	}
	return nil
}

// pageSDK reads all pages under the provider's existing API limiter.
// Each page consumes one request permit and records its own outcome.
func pageSDK[Client, Resp any](a *aliyun, region, product, action string, open func(string) (Client, error),
	call func(Client, string) (Resp, error), consume func(Resp) string) error {
	c, err := open(region)
	if err != nil {
		return err
	}
	for nextToken := ""; ; {
		a.acceptRequest(product, action, false)
		start := time.Now()
		response, err := call(c, nextToken)
		reportRequest(product+"."+action, start, err)
		if err != nil {
			return fmt.Errorf("%s %s in %s: %w", product, action, region, err)
		}
		nextToken = consume(response)
		if nextToken == "" {
			return nil
		}
	}
}

// sdkWrite records one mutation submission, leaving readback decisions to its caller.
func sdkWrite[Client any](a *aliyun, region, product, owner, action, target string, open func(string) (Client, error),
	call func(Client) (string, error)) error {
	c, err := open(region)
	if err != nil {
		return err
	}
	a.acceptRequest(product, action, true)
	if product == "NLB" {
		blog.Infof("aliyun nlb write begin: action=%s listener=%s target=%s", action, owner, target)
	}
	start := time.Now()
	jobID, err := call(c)
	reportRequest(product+"."+action, start, err)
	if product == "NLB" {
		blog.Infof("aliyun nlb write end: action=%s listener=%s target=%s jobID=%s err=%v", action, owner, target, jobID, err)
	} else {
		blog.Infof("aliyun alb write: action=%s listener=%s target=%s err=%v", action, owner, target, err)
	}
	if err != nil {
		return fmt.Errorf("%s %s: %w", product, action, err)
	}
	return nil
}

// collectTags converts SDK tag slices into a key-value map, ignoring entries with empty keys.
func collectTags[T any](items []T, kv func(T) (*string, *string)) map[string]string {
	if len(items) == 0 {
		return nil
	}
	tags := make(map[string]string, len(items))
	for _, item := range items {
		k, v := kv(item)
		if key := dara.StringValue(k); key != "" {
			tags[key] = dara.StringValue(v)
		}
	}
	return tags
}

// nlbErrorCode extracts the Aliyun error code from either tea.SDKError or dara.SDKError.
func nlbErrorCode(err error) string {
	var teaErr *tea.SDKError
	if errors.As(err, &teaErr) {
		return dara.StringValue(teaErr.Code)
	}
	var daraErr *dara.SDKError
	if errors.As(err, &daraErr) {
		return dara.StringValue(daraErr.Code)
	}
	return ""
}

// nlbErrorStatus extracts the HTTP status code from either tea.SDKError or dara.SDKError.
func nlbErrorStatus(err error) int {
	var teaErr *tea.SDKError
	if errors.As(err, &teaErr) {
		return dara.IntValue(teaErr.StatusCode)
	}
	var daraErr *dara.SDKError
	if errors.As(err, &daraErr) {
		return dara.IntValue(daraErr.StatusCode)
	}
	return 0
}

// isNotFoundError reports whether err is an HTTP 404 matching the expected NLB resource error code.
func isNotFoundError(err error, code string) bool {
	if err == nil || nlbErrorStatus(err) != http.StatusNotFound {
		return false
	}
	return code == "" || strings.EqualFold(nlbErrorCode(err), code)
}

// isTransientBusyError identifies retryable throttling or resource-in-progress NLB errors.
func isTransientBusyError(err error) bool {
	code := nlbErrorCode(err)
	lower := strings.ToLower(code)
	return lower == "systembusy" || lower == "serviceunavailable" ||
		lower == "throttling" || strings.HasPrefix(lower, "throttling.") ||
		strings.HasPrefix(lower, "resourceinuse.") ||
		strings.HasPrefix(lower, "incorrectstatus.") ||
		strings.HasPrefix(lower, "resourceinconfiguring")
}

// isPortConflictError reports whether err indicates the NLB port is already occupied by another listener.
func isPortConflictError(err error) bool {
	code := nlbErrorCode(err)
	return strings.EqualFold(code, nlbCodePortConflict) || strings.EqualFold(code, "ResourceAlreadyExist.Listener")
}

// wrapTransientErr converts transient busy errors into an in-progress error for cloud polling.
func wrapTransientErr(err error) error {
	if err == nil {
		return nil
	}
	if isTransientBusyError(err) {
		return &pendingError{message: err.Error(), cause: err}
	}
	return err
}

// pendingError marks an operation still in progress inside the adapter.
type pendingError struct {
	message string
	cause   error
}

// Error returns the last observed cloud state.
func (e *pendingError) Error() string { return e.message }

// Unwrap returns the underlying SDK error, when present.
func (e *pendingError) Unwrap() error { return e.cause }

func isPending(err error) bool {
	var pending *pendingError
	return errors.As(err, &pending)
}

// pendingErr describes an in-progress cloud operation.
func pendingErr(action, target, status string) error {
	return &pendingError{
		message: fmt.Sprintf("%s %s is %s", action, target, status),
	}
}

// groupHealth describes a health API's exceptional members. Normal members come from membership readback.
type groupHealth struct {
	enabled  bool
	abnormal map[memberKey]string
}

type healthMember interface {
	GetServerIp() *string
	GetPort() *int32
	GetStatus() *string
}

func collectAbnormal[T healthMember](into map[memberKey]string, items []T) {
	for _, item := range items {
		key := memberKey{dara.StringValue(item.GetServerIp()), int(dara.Int32Value(item.GetPort()))}
		into[key] = dara.StringValue(item.GetStatus())
	}
}

func (h groupHealth) memberStatus(server *nlbServer) string {
	status, abnormal := h.abnormal[memberKey{server.IP, server.Port}]
	switch {
	case !h.enabled:
		return cloud.BackendHealthStatusUnknown
	case !abnormal:
		return cloud.BackendHealthStatusHealthy
	case strings.EqualFold(status, "Unhealthy"):
		return cloud.BackendHealthStatusUnhealthy
	default:
		return cloud.BackendHealthStatusUnknown
	}
}

// uniqueHealthStatuses keeps a single metric per label set and gives unhealthy observations precedence.
func uniqueHealthStatuses(statuses []*cloud.BackendHealthStatus) []*cloud.BackendHealthStatus {
	positions := make(map[cloud.BackendHealthStatus]*cloud.BackendHealthStatus, len(statuses))
	out := statuses[:0]
	rank := map[string]int{cloud.BackendHealthStatusHealthy: 0, cloud.BackendHealthStatusUnknown: 1,
		cloud.BackendHealthStatusUnhealthy: 2}
	for _, status := range statuses {
		key := *status
		key.Status = ""
		if known := positions[key]; known != nil {
			if rank[status.Status] > rank[known.Status] {
				known.Status = status.Status
			}
			continue
		}
		positions[key] = status
		out = append(out, status)
	}
	return out
}
