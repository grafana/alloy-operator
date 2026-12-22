// Command alloy-operator manages Grafana Alloy instances described by Alloy custom resources.
package main

import (
	"flag"
	"fmt"
	"os"
	"runtime"
	"strings"

	"github.com/go-logr/logr"
	"github.com/prometheus/client_golang/prometheus"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/kubernetes"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	ctrlmetrics "sigs.k8s.io/controller-runtime/pkg/metrics"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	"github.com/grafana/alloy-operator/internal/charts"
	"github.com/grafana/alloy-operator/internal/controller"
	"github.com/grafana/alloy-operator/internal/logging"
)

func main() {
	var (
		metricsAddr, probeAddr, leaderID, cacheDir string
		leaderElect, allowRemote                   bool
		registry, repoURL                          string
	)
	flag.StringVar(&metricsAddr, "metrics-bind-address", "0", "Address the metrics endpoint binds to; 0 disables it.")
	flag.StringVar(&probeAddr, "health-probe-bind-address", ":8081", "Address the probe endpoint binds to.")
	flag.BoolVar(&leaderElect, "leader-elect", false, "Enable leader election.")
	flag.StringVar(&leaderID, "leader-election-id", "alloy-operator", "Leader election lease name.")
	flag.BoolVar(&allowRemote, "allow-remote-charts", false, "Fetch Alloy chart versions that are not embedded from the network.")
	flag.StringVar(&registry, "chart-registry", charts.DefaultRegistry, "OCI registry reference (no scheme) for remote charts; empty disables OCI.")
	flag.StringVar(&repoURL, "chart-repo-url", charts.DefaultRepoURL, "Helm repository URL for remote charts not found in OCI; empty disables it.")
	flag.StringVar(&cacheDir, "chart-cache-dir", "", "Directory to cache remotely fetched charts; empty keeps them in memory only.")
	// Same flag names as operator-sdk's helm-operator, so existing `extraArgs` keep working.
	var logOpts logging.Options
	flag.StringVar(&logOpts.Encoder, "zap-encoder", "json", "Log encoding: json or console.")
	flag.StringVar(&logOpts.Level, "zap-log-level", "info", "Log level: debug, info, error, or a positive integer.")
	flag.BoolVar(&logOpts.Devel, "zap-devel", false, "Development mode: console encoder and debug level unless set.")
	// Accepted and ignored, to not break deployments that pass them to helm-operator.
	for _, name := range []string{"zap-stacktrace-level", "zap-time-encoding", "zap-sample"} {
		flag.String(name, "", "Ignored; accepted for compatibility with helm-operator.")
	}
	flag.Parse()

	logger, err := logging.New(os.Stderr, logOpts)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	ctrl.SetLogger(logger)
	setup := logger.WithName("setup")

	store, err := charts.NewStore()
	if err != nil {
		fatal(setup, err, "loading embedded charts")
	}
	store.AllowRemote, store.CacheDir = allowRemote, cacheDir
	store.Sources = charts.Sources{Registry: registry, RepoURL: repoURL}
	registerBuildInfo(store.DefaultVersion)
	setup.Info("charts", "default", store.DefaultVersion, "embedded", store.Versions(), "allowRemote", allowRemote)

	opts := ctrl.Options{
		Scheme:                 clientgoscheme.Scheme,
		Metrics:                metricsserver.Options{BindAddress: metricsAddr},
		HealthProbeBindAddress: probeAddr,
		LeaderElection:         leaderElect,
		LeaderElectionID:       leaderID,
		// Hand the lease over immediately on shutdown so rollouts do not wait for it to expire.
		LeaderElectionReleaseOnCancel: true,
	}
	clusterWide := true
	if ns := strings.TrimSpace(os.Getenv("WATCH_NAMESPACE")); ns != "" {
		clusterWide = false
		opts.Cache = cache.Options{DefaultNamespaces: map[string]cache.Config{}}
		for _, n := range strings.Split(ns, ",") {
			opts.Cache.DefaultNamespaces[strings.TrimSpace(n)] = cache.Config{}
		}
	}
	cfg := ctrl.GetConfigOrDie()
	mgr, err := ctrl.NewManager(cfg, opts)
	if err != nil {
		fatal(setup, err, "creating manager")
	}
	cs, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		fatal(setup, err, "creating clientset")
	}
	var disc discovery.DiscoveryInterface = cs.Discovery()

	if err := (&controller.AlloyReconciler{Client: mgr.GetClient(), Reader: mgr.GetAPIReader(), Charts: store, Discovery: disc, WatchClusterScoped: clusterWide}).SetupWithManager(mgr); err != nil {
		fatal(setup, err, "setting up controller")
	}
	if err := mgr.AddHealthzCheck("healthz", healthz.Ping); err != nil {
		fatal(setup, err, "adding healthz")
	}
	if err := mgr.AddReadyzCheck("readyz", healthz.Ping); err != nil {
		fatal(setup, err, "adding readyz")
	}
	setup.Info("starting manager", "clusterWide", clusterWide)
	if err := mgr.Start(ctrl.SetupSignalHandler()); err != nil {
		fatal(setup, err, "running manager")
	}
}

func fatal(l logr.Logger, err error, msg string) {
	l.Error(err, msg)
	os.Exit(1)
}

// version is set at build time (-ldflags "-X main.version=...").
var version = "dev"

// registerBuildInfo exposes alloy_operator_build_info (replaces helm-operator's helm_operator_build_info).
func registerBuildInfo(defaultChart string) {
	g := prometheus.NewGauge(prometheus.GaugeOpts{
		Name:        "alloy_operator_build_info",
		Help:        "A metric with a constant '1' value labeled with the operator version, Go version and default Alloy chart version.",
		ConstLabels: prometheus.Labels{"version": version, "go_version": runtime.Version(), "default_chart": defaultChart},
	})
	g.Set(1)
	ctrlmetrics.Registry.MustRegister(g)
}
