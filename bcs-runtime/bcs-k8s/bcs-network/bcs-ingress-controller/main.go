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

// Package main xxx
package main

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/Tencent/bk-bcs/bcs-common/common/blog"
	"github.com/Tencent/bk-bcs/bcs-common/common/http/httpserver"
	"github.com/Tencent/bk-bcs/bcs-common/common/http/ipv6server"
	clbv1 "github.com/Tencent/bk-bcs/bcs-k8s/kubedeprecated/apis/clb/v1"
	federationv1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/federation/v1"
	networkextensionv1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"
	restful "github.com/emicklei/go-restful"
	gocache "github.com/patrickmn/go-cache"
	"github.com/pkg/errors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	_ "k8s.io/client-go/plugin/pkg/client/auth/gcp"
	"k8s.io/client-go/rest"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	"sigs.k8s.io/controller-runtime/pkg/metrics"

	hostnetportctrl "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/hostnetportcontroller"
	ingressctrl "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/ingresscontroller"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/check"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud/aliyun"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud/aws"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud/azure"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud/gcp"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud/ibm"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud/namespacedlb"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud/namespacedssl"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud/tencentcloud"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloudcollector"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloudnode"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloudnode/native"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/conflicthandler"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/constant"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/eventer"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/generator"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/hostnetportpoolcache"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/httpsvr"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/ingresscache"
	internalmetric "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/metrics"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/nodecache"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/option"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/portpoolcache"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/webhookserver"
	listenerctrl "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/listenercontroller"
	namespacectrl "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/namespacecontroller"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/nodecontroller"
	portbindingctrl "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/portbindingcontroller"
	portpoolctrl "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/portpoolcontroller"
)

var (
	scheme = runtime.NewScheme()
)

func init() {
	_ = clientgoscheme.AddToScheme(scheme)
	_ = networkextensionv1.AddToScheme(scheme)
	_ = federationv1.AddToScheme(scheme)
	_ = clbv1.AddToScheme(scheme)
}

// nolint  funlen
func main() {

	opts := &option.ControllerOption{}
	opts.BindFromCommandLine()

	blog.InitLogs(opts.LogConfig)
	defer blog.CloseLogs()

	ctrl.SetLogger(zap.New(zap.UseDevMode(false)))

	opts.SetFromEnv()
	ctx, cancel := context.WithCancel(context.Background())
	go StartSignalHandler(cancel, 3)

	mgr := initControllerManager(opts)
	runPrometheusMetrics(opts)

	eventWatcher := startEventWatcher(ctx)

	validater, lbClient, nodeClient := initClient(ctx, opts, mgr.GetClient(), eventWatcher)
	portPoolCache := initPortPoolCache(opts)

	if len(opts.Region) == 0 {
		blog.Errorf("region cannot be empty")
		os.Exit(1)
	}

	// 用于异步处理listener删除
	listenerHelper := listenerctrl.NewListenerHelper(mgr.GetClient())
	// 缓存Ingress使用到的LB信息 （会在Check中定时刷新）
	lbIDCache := gocache.New(time.Duration(opts.LBCacheExpiration)*time.Minute, 120*time.Minute)
	lbNameCache := gocache.New(time.Duration(opts.LBCacheExpiration)*time.Minute, 120*time.Minute)
	ingressConverter, err := generator.NewIngressConverter(&generator.IngressConverterOpt{
		DefaultRegion:     opts.Region,
		IsTCPUDPPortReuse: opts.IsTCPUDPPortReuse,
		Cloud:             opts.Cloud,
		ExemptNamespaces:  option.ParseExemptNamespaces(opts.NamespaceScopeExemptNamespaces),
	}, mgr.GetClient(), validater, lbClient, listenerHelper, lbIDCache, lbNameCache,
		mgr.GetEventRecorderFor("bcs-ingress-controller"))
	if err != nil {
		blog.Errorf("create ingress converter failed, err %s", err.Error())
		os.Exit(1)
	}

	nodeCache := nodecache.NewNodeCache(mgr.GetClient(), nodeClient, opts.NodeExternalWorkerEnable,
		opts.NodeExternalIPConfigmap, opts.PodNamespace)
	setupIngressController(ctx, mgr, opts, ingressConverter)

	if err = setupListenerControllers(ctx, opts, mgr, lbClient, lbIDCache); err != nil {
		blog.Errorf("%v", err)
		os.Exit(1)
	}

	nodeBindCache, err := setupPortControllers(ctx, opts, mgr, lbClient, portPoolCache, lbIDCache, lbNameCache)
	if err != nil {
		blog.Errorf("%v", err)
		os.Exit(1)
	}

	namespaceReconciler := namespacectrl.NewNamespaceReconciler(ctx, mgr.GetClient(), nodeBindCache)
	if err = namespaceReconciler.SetupWithManager(mgr); err != nil {
		blog.Errorf("unable to create namespace reconciler, err %v", err)
		os.Exit(1)
	}

	setupNodeController(ctx, mgr, opts, nodeCache, nodeClient)

	hostnetCache, err := setupHostNetControllers(ctx, mgr)
	if err != nil {
		blog.Errorf("%v", err)
		os.Exit(1)
	}

	conflictHandler := initConflictHandler(ctx, opts, mgr, ingressConverter)
	// init webhook server
	webhookServerOpts := &webhookserver.ServerOption{
		Addrs:          opts.PodIPs,
		Port:           opts.Port,
		ServerCertFile: opts.ServerCertFile,
		ServerKeyFile:  opts.ServerKeyFile,
	}
	webhookServer, err := webhookserver.NewHookServer(webhookServerOpts, mgr.GetClient(), lbClient, portPoolCache,
		validater, ingressConverter, conflictHandler, opts.NodePortBindingNs,
		mgr.GetEventRecorderFor("bcs-ingress-controller"))
	if err != nil {
		blog.Errorf("create hook server failed, err %s", err.Error())
		os.Exit(1) // nolint
	}
	mgr.Add(webhookServer) // nolint

	// init cloud loadbalance backend status collector
	initCloudCollector(opts, lbClient, mgr.GetClient())

	blog.Infof("starting manager")

	err = initHttpServer(opts, mgr, nodeCache, nodeBindCache, validater)
	if err != nil {
		blog.Errorf("init http server failed: %v", err.Error())
		os.Exit(1)
	}
	blog.Infof("starting http server")

	// 定时执行检查
	checkRunner := check.NewCheckRunner(ctx)
	checkRunner.
		Register(check.NewPortBindChecker(mgr.GetClient(), mgr.GetEventRecorderFor("bcs-ingress-controller")),
			check.CheckPerMin).
		Register(check.NewListenerChecker(mgr.GetClient(), listenerHelper), check.CheckPerMin).
		Register(check.NewIngressChecker(mgr.GetClient(), lbClient, lbIDCache, lbNameCache,
			opts.LBCacheExpiration, validater), check.CheckPerMin).
		Register(check.NewPortLeakChecker(mgr.GetClient(), portPoolCache, opts.PortLeakThresholdSecs), check.CheckPerMin).
		Register(check.NewHostNetSegmentChecker(mgr.GetClient(), hostnetCache), check.CheckPerMin)

	registerCertificateChecker(ctx, opts, mgr.GetClient(), lbClient, checkRunner)

	checkRunner.Start()
	blog.Infof("starting check runner")

	if err = mgr.Start(ctrl.SetupSignalHandler()); err != nil {
		blog.Errorf("problem running manager, err %s", err.Error())
		os.Exit(1)
	}
}

func initControllerManager(opts *option.ControllerOption) ctrl.Manager {
	mgr, err := ctrl.NewManager(ctrl.GetConfigOrDie(), ctrl.Options{
		Scheme:                  scheme,
		MetricsBindAddress:      "0", // "0"表示禁用默认的Metric Service， 需要使用自己的实现支持IPV6
		LeaderElection:          true,
		LeaderElectionID:        "33fb49e.cloudlbconroller.bkbcs.tencent.com",
		LeaderElectionNamespace: opts.ElectionNamespace,
		NewClient: func(cache cache.Cache, config *rest.Config, options client.Options) (client.Client, error) {
			// 调高对K8S client的QPS限制，优化大批量监听器时的处理效率
			config.QPS = float32(opts.KubernetesQPS)
			config.Burst = opts.KubernetesBurst
			// Create the Client for Write operations.
			c, err := client.New(config, options)
			if err != nil {
				return nil, err
			}

			return &client.DelegatingClient{
				Reader: &client.DelegatingReader{
					CacheReader:  cache,
					ClientReader: c,
				},
				Writer:       c,
				StatusClient: c,
			}, nil
		},
	})
	if err != nil {
		blog.Errorf("unable to start manager, err %s", err.Error())
		os.Exit(1)
	}
	return mgr
}

func startEventWatcher(ctx context.Context) eventer.WatchEventInterface {
	// init event watcher
	k8sClient, err := initInClusterClient()
	if err != nil {
		blog.Fatalf("init in-cluster client failed: %v", err)
	}
	eventWatcher := eventer.NewKubeEventer(k8sClient)
	if err = eventWatcher.Init(); err != nil {
		blog.Fatalf("init event watcher failed: %v", err)
	}
	go eventWatcher.Start(ctx)
	return eventWatcher
}

func setupIngressController(ctx context.Context, mgr ctrl.Manager, opts *option.ControllerOption,
	ingressConverter *generator.IngressConverter) {
	// ingressCache 缓存ingress相关的service/workload信息，避免量大时影响ingress调谐时间
	ingressCache := ingresscache.NewDefaultCache(opts.Cloud)
	if err := (&ingressctrl.IngressReconciler{
		Ctx:                             ctx,
		Client:                          mgr.GetClient(),
		Log:                             ctrl.Log.WithName("controllers").WithName("Ingress"),
		Option:                          opts,
		IngressEventer:                  mgr.GetEventRecorderFor("bcs-ingress-controller"),
		EpsFIlter:                       ingressctrl.NewEndpointsFilter(mgr.GetClient(), ingressCache),
		PodFilter:                       ingressctrl.NewPodFilter(mgr.GetClient(), ingressCache),
		MultiClusterEndpointSliceFilter: ingressctrl.NewMultiClusterEpsFilter(mgr.GetClient(), ingressCache),
		IngressConverter:                ingressConverter,
		Cache:                           ingressCache,
	}).SetupWithManager(mgr); err != nil {
		blog.Errorf("unable to create ingress reconciler, err %s", err.Error())
		os.Exit(1)
	}
}

func setupNodeController(ctx context.Context, mgr ctrl.Manager, opts *option.ControllerOption,
	nodeCache *nodecache.NodeCache, nodeClient cloudnode.NodeClient) {
	if opts.NodeInfoExporterOpen {
		nodeReconciler := nodecontroller.NewNodeReconciler(ctx, mgr.GetClient(),
			mgr.GetEventRecorderFor("bcs-ingress-controller"), opts, nodeCache, nodeClient)
		if err := nodeReconciler.SetupWithManager(mgr); err != nil {
			blog.Errorf("unable to create node reconciler, err %s", err.Error())
			os.Exit(1)
		}
	}
}

// registerCertificateChecker configures the optional provider-specific certificate metadata reader.
func registerCertificateChecker(ctx context.Context, opts *option.ControllerOption, cli client.Client,
	lbClient cloud.LoadBalance, runner *check.CheckRunner) {
	if !opts.CertificateCheckEnabled {
		return
	}
	if reader, ok := lbClient.(cloud.CertificateExpiryReader); ok {
		runner.Register(check.NewCertificateExpiryChecker(cli, reader), check.CertificateCheckerRegisterInterval)
		return
	}
	if !check.ShouldRegisterCertificateChecker(opts.Cloud, true) {
		return
	}

	sslClient, err := tencentcloud.NewSSLClient()
	if err != nil {
		blog.Errorf("init ssl client for certificate checker failed, err %s", err.Error())
		os.Exit(1)
	}
	var namespacedSSL *namespacedssl.NamespacedSSL
	if opts.IsNamespaceScope {
		namespacedSSL = namespacedssl.NewNamespacedSSL(ctx, cli, sslClient,
			option.ParseExemptNamespaces(opts.NamespaceScopeExemptNamespaces))
	}
	runner.Register(check.NewCertificateChecker(cli, sslClient, namespacedSSL, opts),
		check.CertificateCheckerRegisterInterval)
	blog.Infof("registered certificate checker with 60 minute interval")
}

// initPortPoolCache initializes and starts the PortPool cache for the configured cloud provider.
func initPortPoolCache(opts *option.ControllerOption) *portpoolcache.Cache {
	portPoolCache := portpoolcache.NewCache(opts.Cloud)
	go portPoolCache.Start()
	return portPoolCache
}

// initConflictHandler registers the cache index before the admission server starts.
func initConflictHandler(ctx context.Context, opts *option.ControllerOption, mgr manager.Manager,
	converter *generator.IngressConverter) *conflicthandler.ConflictHandler {
	handler := conflicthandler.NewConflictHandler(opts.ConflictCheckOpen, opts.IsTCPUDPPortReuse, opts.Region,
		mgr.GetClient(), converter, mgr.GetEventRecorderFor("bcs-ingress-controller"))
	if err := handler.IndexPoolListeners(ctx, mgr.GetFieldIndexer()); err != nil {
		blog.Errorf("index PortPool Listeners failed: %v", err)
		os.Exit(1)
	}
	return handler
}

// initCloudCollector starts and registers the cloud backend health collector when supported.
func initCloudCollector(opts *option.ControllerOption, lbClient cloud.LoadBalance, cli client.Client) {
	collector := cloudcollector.NewCloudCollector(lbClient, cli, opts.HealthCheckIntervalSecs)
	go collector.Start()
	metrics.Registry.MustRegister(collector)
}

// initInClusterClient return client from clsuter config
func initInClusterClient() (*kubernetes.Clientset, error) {
	cfg, err := rest.InClusterConfig()
	if err != nil {
		return nil, errors.Wrapf(err, "get in-cluster config failed")
	}
	cli, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return nil, errors.Wrapf(err, "create in-cluster client failed")
	}
	return cli, nil
}

// runPrometheusMetrics starting prometheus metrics handler
func runPrometheusMetrics(op *option.ControllerOption) {
	http.Handle("/metrics", promhttp.HandlerFor(metrics.Registry, promhttp.HandlerOpts{}))
	// ipv4 ipv6
	ipv6Server := ipv6server.NewIPv6Server(op.PodIPs, strconv.Itoa(op.MetricPort), "", nil)
	// 启动server，同时监听v4、v6地址
	go func() {
		if err := ipv6Server.ListenAndServe(); err != nil {
			blog.Errorf("metric server listen err: %v", err)
		}
	}()

	internalmetric.ControllerInfo.WithLabelValues(op.ImageTag, op.Cloud).Set(1)
}

// initHttpServer init ingress controller http server
// httpServer提供
// 1. 集群内Ingress/PortPool/PortBinding/Listener等信息的查询
// 2. 维护节点信息，提供接口给Pod获取所在节点的信息
func initHttpServer(op *option.ControllerOption, mgr manager.Manager, nodeCache *nodecache.NodeCache,
	nodeBindCache *portbindingctrl.NodePortBindingCache, validater cloud.Validater) error {
	server := httpserver.NewHttpServer(op.HttpServerPort, op.Address, "")
	if op.Conf.ServCert.IsSSL {
		server.SetSsl(op.Conf.ServCert.CAFile, op.Conf.ServCert.CertFile, op.Conf.ServCert.KeyFile,
			op.Conf.ServCert.CertPasswd)
	}

	// server.SetInsecureServer(op.Conf.InsecureAddress, op.Conf.InsecurePort)
	server.SetInsecureServer(op.Address, op.HttpServerPort)
	ws := server.NewWebService("/ingresscontroller", []restful.FilterFunction{globalLoggingFilter})
	httpServerClient := &httpsvr.HttpServerClient{
		Mgr:               mgr,
		NodeCache:         nodeCache,
		Ops:               op,
		NodePortBindCache: nodeBindCache,
		IngressLiConverter: httpsvr.NewBindStatusConverter(mgr.GetClient(), op.Cloud, op.IsNamespaceScope,
			op.IsTCPUDPPortReuse, op.NamespaceScopeExemptNamespaces, validater),
	}
	// aga supporter can only be init when use
	if op.Cloud == constant.CloudAWS {
		httpServerClient.AgaSupporter = aws.NewAgaSupporter()
	}
	httpsvr.InitRouters(ws, httpServerClient)

	router := server.GetRouter()
	webContainer := server.GetWebContainer()
	router.Handle("/ingresscontroller/{sub_path:.*}", webContainer)
	if err := server.ListenAndServeMux(op.Conf.VerifyClientTLS); err != nil {
		return fmt.Errorf("http ListenAndServe error %s", err.Error())
	}
	return nil
}

// initClient 根据使用云厂商的不同，返回对应云厂商的实现
func initClient(ctx context.Context, opts *option.ControllerOption, cli client.Client,
	eventWatcher eventer.WatchEventInterface) (cloud.Validater, cloud.LoadBalance, cloudnode.NodeClient) {
	exemptNsMap := option.ParseExemptNamespaces(opts.NamespaceScopeExemptNamespaces)
	switch opts.Cloud {
	case constant.CloudTencent:
		return initTencentCloudClient(ctx, opts, cli, eventWatcher, exemptNsMap)
	case constant.CloudAWS:
		return initAWSClient(ctx, opts, cli, eventWatcher, exemptNsMap)
	case constant.CloudGCP:
		return initGCPClient(ctx, opts, cli, eventWatcher, exemptNsMap)
	case constant.CloudAzure:
		return initAzureClient(ctx, opts, cli, eventWatcher, exemptNsMap)
	case constant.CloudIBM:
		return initIBMClient(ctx, opts, cli, eventWatcher, exemptNsMap)
	case constant.CloudAliyun:
		return initAliyunClient(ctx, opts, cli, eventWatcher, exemptNsMap)
	default:
		blog.Errorf("unknown cloud type '%s'", opts.Cloud)
		os.Exit(1)
	}
	return nil, nil, nil
}

// newNamespacedLBWithExempt 构造 NamespacedLB。当 exemptNsMap 非空时，调用 makeDefaultClient
// 构造一个基于 controller 全局密钥的 defaultClient，供豁免命名空间复用；否则 defaultClient 为 nil，
// 所有命名空间均走各自的 per-ns Secret/ControllerConfig 路径。
func newNamespacedLBWithExempt(
	ctx context.Context,
	cli client.Client,
	eventWatcher eventer.WatchEventInterface,
	newLBFunc func(map[string][]byte, client.Client, eventer.WatchEventInterface) (cloud.LoadBalance, error),
	makeDefaultClient func() (cloud.LoadBalance, error),
	exemptNsMap map[string]struct{},
	cloudName string,
) *namespacedlb.NamespacedLB {
	var defaultClient cloud.LoadBalance
	if len(exemptNsMap) > 0 {
		var err error
		defaultClient, err = makeDefaultClient()
		if err != nil {
			blog.Errorf("init default %s client for exempt namespaces failed, err %s", cloudName, err.Error())
			os.Exit(1)
		}
	}
	// NameSpacedLB在处理监听器时，会使用对应命名空间下的Secret作为云密钥；
	// 豁免命名空间直接复用 defaultClient（controller 全局密钥）。
	return namespacedlb.NewNamespacedLB(ctx, cli, eventWatcher, newLBFunc, defaultClient, exemptNsMap)
}

func initTencentCloudClient(ctx context.Context, opts *option.ControllerOption, cli client.Client,
	eventWatcher eventer.WatchEventInterface, exemptNsMap map[string]struct{}) (
	cloud.Validater, cloud.LoadBalance, cloudnode.NodeClient) {
	var lbClient cloud.LoadBalance
	if !opts.IsNamespaceScope {
		var err error
		lbClient, err = tencentcloud.NewClb()
		if err != nil {
			blog.Errorf("init cloud failed, err %s", err.Error())
			os.Exit(1)
		}
	} else {
		lbClient = newNamespacedLBWithExempt(ctx, cli, eventWatcher,
			tencentcloud.NewClbWithSecret,
			func() (cloud.LoadBalance, error) { return tencentcloud.NewClb() },
			exemptNsMap, "clb")
	}
	return tencentcloud.NewClbValidater(), lbClient, native.NewNativeNodeClient()
}

func initAWSClient(ctx context.Context, opts *option.ControllerOption, cli client.Client,
	eventWatcher eventer.WatchEventInterface, exemptNsMap map[string]struct{}) (
	cloud.Validater, cloud.LoadBalance, cloudnode.NodeClient) {
	var lbClient cloud.LoadBalance
	if !opts.IsNamespaceScope {
		var err error
		lbClient, err = aws.NewElb()
		if err != nil {
			blog.Errorf("init cloud failed, err %s", err.Error())
			os.Exit(1)
		}
	} else {
		lbClient = newNamespacedLBWithExempt(ctx, cli, eventWatcher,
			aws.NewElbWithSecret,
			func() (cloud.LoadBalance, error) { return aws.NewElb() },
			exemptNsMap, "elb")
	}
	return aws.NewELbValidater(), lbClient, native.NewNativeNodeClient()
}

func initGCPClient(ctx context.Context, opts *option.ControllerOption, cli client.Client,
	eventWatcher eventer.WatchEventInterface, exemptNsMap map[string]struct{}) (
	cloud.Validater, cloud.LoadBalance, cloudnode.NodeClient) {
	var lbClient cloud.LoadBalance
	if !opts.IsNamespaceScope {
		var err error
		lbClient, err = gcp.NewGclb(cli, eventWatcher)
		if err != nil {
			blog.Errorf("init cloud failed, err %s", err.Error())
			os.Exit(1)
		}
	} else {
		lbClient = newNamespacedLBWithExempt(ctx, cli, eventWatcher,
			gcp.NewGclbWithSecret,
			func() (cloud.LoadBalance, error) { return gcp.NewGclb(cli, eventWatcher) },
			exemptNsMap, "gclb")
	}
	return gcp.NewGclbValidater(), lbClient, native.NewNativeNodeClient()
}

// initIBMClient builds the IBM ALB client. With namespace scope disabled it uses the global credentials;
// with namespace scope enabled it builds a per-namespace client from each namespace's Secret, and exempt
// namespaces reuse the global client.
func initIBMClient(ctx context.Context, opts *option.ControllerOption, cli client.Client,
	eventWatcher eventer.WatchEventInterface, exemptNsMap map[string]struct{}) (
	cloud.Validater, cloud.LoadBalance, cloudnode.NodeClient) {
	var lbClient cloud.LoadBalance
	if !opts.IsNamespaceScope {
		alb, err := ibm.NewALB(ctx, cli, opts.BcsClusterID)
		if err != nil {
			blog.Errorf("init cloud failed, err %s", err.Error())
			os.Exit(1)
		}
		lbClient = alb.SetDefaultRegion(opts.Region)
	} else {
		lbClient = newNamespacedLBWithExempt(ctx, cli, eventWatcher,
			func(data map[string][]byte, c client.Client, watcher eventer.WatchEventInterface) (cloud.LoadBalance, error) {
				lb, err := ibm.NewALBWithSecret(ctx, data, c, watcher, opts.BcsClusterID)
				if err != nil {
					return nil, err
				}
				if alb, ok := lb.(*ibm.ALB); ok {
					alb.SetDefaultRegion(opts.Region)
				}
				return lb, nil
			},
			func() (cloud.LoadBalance, error) {
				alb, err := ibm.NewALB(ctx, cli, opts.BcsClusterID)
				if err != nil {
					return nil, err
				}
				return alb.SetDefaultRegion(opts.Region), nil
			},
			exemptNsMap, "ibm alb")
	}
	return ibm.NewValidaterWithRegion(opts.Region), lbClient, native.NewNativeNodeClient()
}

func initAliyunClient(ctx context.Context, opts *option.ControllerOption, cli client.Client,
	eventWatcher eventer.WatchEventInterface, exemptNsMap map[string]struct{}) (
	cloud.Validater, cloud.LoadBalance, cloudnode.NodeClient) {
	var lbClient cloud.LoadBalance
	if !opts.IsNamespaceScope {
		var err error
		lbClient, err = aliyun.NewAliyun(cli, opts.Region)
		if err != nil {
			blog.Errorf("init cloud failed, err %s", err.Error())
			os.Exit(1)
		}
	} else {
		scoped := newNamespacedLBWithExempt(ctx, cli, eventWatcher,
			func(data map[string][]byte, c client.Client, _ eventer.WatchEventInterface) (cloud.LoadBalance, error) {
				return aliyun.NewAliyunWithSecret(data, c, opts.Region)
			},
			func() (cloud.LoadBalance, error) { return aliyun.NewAliyun(cli, opts.Region) },
			exemptNsMap, "aliyun")
		lbClient = &namespacedlb.ScopedMetadataLB{NamespacedLB: scoped, UptimeProbeTargets: aliyun.ProbeTargets{}}
	}
	return aliyun.NewAliyunValidater(opts.IsTCPUDPPortReuse), lbClient, native.NewNativeNodeClient()
}

func initAzureClient(ctx context.Context, opts *option.ControllerOption, cli client.Client,
	eventWatcher eventer.WatchEventInterface, exemptNsMap map[string]struct{}) (
	cloud.Validater, cloud.LoadBalance, cloudnode.NodeClient) {
	var lbClient cloud.LoadBalance
	if !opts.IsNamespaceScope {
		var err error
		lbClient, err = azure.NewAlb()
		if err != nil {
			blog.Errorf("init cloud failed, err %s", err.Error())
			os.Exit(1)
		}
	} else {
		lbClient = newNamespacedLBWithExempt(ctx, cli, eventWatcher,
			azure.NewAlbWithSecret,
			func() (cloud.LoadBalance, error) { return azure.NewAlb() },
			exemptNsMap, "alb")
	}
	return azure.NewAlbValidater(), lbClient, native.NewNativeNodeClient()
}

// StartSignalHandler trap system signal for exit
func StartSignalHandler(stop context.CancelFunc, gracefulExit int) {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, syscall.SIGTERM, syscall.SIGINT, syscall.SIGQUIT)
	<-ch
	blog.Infof("server received stop signal.")
	// trap system signal, stop
	stop()
	tick := time.NewTicker(time.Second * time.Duration(gracefulExit))
	select {
	case <-ch:
		// double kill, just terminate immediately
		os.Exit(0)
	case <-tick.C:
		// timeout
		return
	}
}

// 全局日志过滤器
func globalLoggingFilter(req *restful.Request, resp *restful.Response, chain *restful.FilterChain) {
	// 打印请求信息
	blog.Infof("Received request: %s %s from %s, contentLength:%d", req.Request.Method, req.Request.URL,
		req.Request.RemoteAddr, req.Request.ContentLength)

	// 继续处理请求
	chain.ProcessFilter(req, resp)
}

// setupListenerControllers registers the Listener reconciler and its uptime check reconciler.
func setupListenerControllers(ctx context.Context, opts *option.ControllerOption,
	mgr manager.Manager, lbClient cloud.LoadBalance, lbIDCache *gocache.Cache) error {
	listenerReconciler := listenerctrl.NewListenerReconciler()
	listenerReconciler.Ctx = ctx
	listenerReconciler.Client = mgr.GetClient()
	listenerReconciler.CloudLb = lbClient
	listenerReconciler.Option = opts
	listenerReconciler.ListenerEventer = mgr.GetEventRecorderFor("bcs-ingress-controller")
	if err := listenerReconciler.SetupWithManager(mgr); err != nil {
		return fmt.Errorf("unable to create listener reconciler, err %w", err)
	}

	listenerByPassReconciler := listenerctrl.NewListenerBypassReconciler(ctx, mgr.GetClient(), lbIDCache, lbClient, opts)
	if err := listenerByPassReconciler.SetupWithManager(mgr); err != nil {
		return fmt.Errorf("unable to create listener-bypass reconciler, err %w", err)
	}
	return nil
}

// setupPortControllers registers the port allocation, binding, and uptime check reconcilers.
func setupPortControllers(ctx context.Context, opts *option.ControllerOption,
	mgr manager.Manager, lbClient cloud.LoadBalance, portPoolCache *portpoolcache.Cache,
	lbIDCache, lbNameCache *gocache.Cache) (*portbindingctrl.NodePortBindingCache, error) {

	portPoolReconciler := portpoolctrl.NewPortPoolReconciler(ctx, opts, lbClient,
		mgr.GetClient(), mgr.GetEventRecorderFor("bcs-ingress-controller"), portPoolCache, lbIDCache, lbNameCache)
	if err := portPoolReconciler.SetupWithManager(mgr); err != nil {
		return nil, fmt.Errorf("unable to create port pool reconciler, err %w", err)
	}

	nodeBindCache := portbindingctrl.NewNodePortBindingCache(mgr.GetClient())
	portBindingReconciler := portbindingctrl.NewPortBindingReconciler(
		ctx, mgr.GetClient(), portPoolCache, mgr.GetEventRecorderFor("bcs-ingress-controller"), nodeBindCache, opts)
	if err := portBindingReconciler.SetupWithManager(mgr); err != nil {
		return nil, fmt.Errorf("unable to create port binding reconciler, err %w", err)
	}

	portBindingBypassReconciler := portbindingctrl.NewPortBindingByPassReconciler(
		ctx, mgr.GetClient(), mgr.GetEventRecorderFor("bcs-ingress-controller"), opts, lbClient)
	if err := portBindingBypassReconciler.SetupWithManager(mgr); err != nil {
		return nil, fmt.Errorf("unable to create port binding bypass reconciler, err %w", err)
	}
	return nodeBindCache, nil
}

func setupHostNetControllers(ctx context.Context,
	mgr manager.Manager) (*hostnetportpoolcache.HostNetPortPoolCache, error) {

	hostnetCache := hostnetportpoolcache.NewHostNetPortPoolCache()
	hostnetEventer := mgr.GetEventRecorderFor("bcs-ingress-controller")

	poolReconciler := hostnetportctrl.NewHostNetPortPoolReconciler(ctx, mgr.GetClient(), hostnetCache, hostnetEventer)
	if err := poolReconciler.SetupWithManager(mgr); err != nil {
		return nil, fmt.Errorf("unable to create hostnet pool reconciler, err %w", err)
	}

	podReconciler := hostnetportctrl.NewHostNetPodReconciler(ctx, mgr.GetClient(), hostnetCache, hostnetEventer)
	if err := podReconciler.SetupWithManager(mgr); err != nil {
		return nil, fmt.Errorf("unable to create hostnet pod reconciler, err %w", err)
	}

	nodeReconciler := hostnetportctrl.NewHostNetNodeReconciler(ctx, mgr.GetClient(), hostnetCache)
	if err := nodeReconciler.SetupWithManager(mgr); err != nil {
		return nil, fmt.Errorf("unable to create hostnet node reconciler, err %w", err)
	}
	return hostnetCache, nil
}
