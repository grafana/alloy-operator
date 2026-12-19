// Command alloy-operator manages Grafana Alloy instances described by Alloy custom resources.
package main

import (
	"flag"
	"log/slog"
	"os"
	"strings"

	"github.com/go-logr/logr"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/kubernetes"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	"github.com/grafana/alloy-operator/internal/charts"
	"github.com/grafana/alloy-operator/internal/controller"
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
	var level slog.LevelVar
	flag.Func("log-level", "debug|info|warn|error (default info)", func(s string) error { return level.UnmarshalText([]byte(s)) })
	flag.Parse()

	logger := logr.FromSlogHandler(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: &level}))
	ctrl.SetLogger(logger)
	setup := logger.WithName("setup")

	store, err := charts.NewStore()
	if err != nil {
		fatal(setup, err, "loading embedded charts")
	}
	store.AllowRemote, store.CacheDir = allowRemote, cacheDir
	store.Sources = charts.Sources{Registry: registry, RepoURL: repoURL}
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
