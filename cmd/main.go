// Command wecert-k8s runs the DomainCertificate controller.
package main

import (
	"flag"
	"os"

	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	"github.com/JerryZ529/wecert-k8s/api/v1alpha1"
	"github.com/JerryZ529/wecert-k8s/internal/controller"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	var metricsAddr, probeAddr, privateIssuerName, acmeIssuerName string
	flag.StringVar(&metricsAddr, "metrics-bind-address", ":8080", "address the metrics endpoint binds to")
	flag.StringVar(&probeAddr, "health-probe-bind-address", ":8081", "address the health probe endpoints bind to")
	flag.StringVar(&privateIssuerName, "private-issuer-name", "wecert-private-ca", "ClusterIssuer behind issuer: private")
	flag.StringVar(&acmeIssuerName, "acme-issuer-name", "wecert-acme", "ClusterIssuer behind issuer: acme")
	// Production logging by default: no stack traces on retries. Pass --zap-devel for verbose logs.
	opts := zap.Options{}
	opts.BindFlags(flag.CommandLine)
	flag.Parse()

	ctrl.SetLogger(zap.New(zap.UseFlagOptions(&opts)))
	setupLog := ctrl.Log.WithName("setup")

	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		setupLog.Error(err, "could not build the scheme")
		os.Exit(1)
	}
	if err := v1alpha1.AddToScheme(scheme); err != nil {
		setupLog.Error(err, "could not register the DomainCertificate types")
		os.Exit(1)
	}

	mgr, err := ctrl.NewManager(ctrl.GetConfigOrDie(), ctrl.Options{
		Scheme:                 scheme,
		Metrics:                metricsserver.Options{BindAddress: metricsAddr},
		HealthProbeBindAddress: probeAddr,
	})
	if err != nil {
		setupLog.Error(err, "could not start the manager")
		os.Exit(1)
	}

	// Secrets are reached directly instead of through the manager's cache:
	// the cache would watch every Secret in the cluster, while the controller
	// only reads and deletes the ones it issued.
	secrets, err := client.New(mgr.GetConfig(), client.Options{Scheme: scheme})
	if err != nil {
		setupLog.Error(err, "could not create the client for Secrets")
		os.Exit(1)
	}
	r := &controller.DomainCertificateReconciler{
		Client:             mgr.GetClient(),
		Secrets:            secrets,
		Scheme:             scheme,
		PrivateIssuerName: privateIssuerName,
		ACMEIssuerName:    acmeIssuerName,
		Recorder:          mgr.GetEventRecorder("wecert-k8s"),
	}
	if err := r.SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "could not set up the controller")
		os.Exit(1)
	}
	if err := mgr.AddHealthzCheck("healthz", healthz.Ping); err != nil {
		setupLog.Error(err, "could not set up the health check")
		os.Exit(1)
	}
	if err := mgr.AddReadyzCheck("readyz", healthz.Ping); err != nil {
		setupLog.Error(err, "could not set up the ready check")
		os.Exit(1)
	}

	setupLog.Info("starting wecert-k8s",
		"version", version, "privateIssuer", privateIssuerName, "acmeIssuer", acmeIssuerName)
	if err := mgr.Start(ctrl.SetupSignalHandler()); err != nil {
		setupLog.Error(err, "manager exited")
		os.Exit(1)
	}
}
