// Command wecert-k8s runs the DomainCertificate controller.
package main

import (
	"flag"
	"fmt"
	"os"
	"strings"

	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	"github.com/JerryZ529/wecert-k8s/api/v1alpha1"
	"github.com/JerryZ529/wecert-k8s/internal/console"
	"github.com/JerryZ529/wecert-k8s/internal/controller"
	"github.com/JerryZ529/wecert-k8s/internal/metrics"
)

// minConsoleTokenLength is the shortest token the console accepts.
const minConsoleTokenLength = 16

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	var metricsAddr, probeAddr, privateIssuerName, acmeIssuerName string
	var consoleAddr, consoleTokenFile, rootCANamespace, rootCASecretName string
	flag.StringVar(&metricsAddr, "metrics-bind-address", ":8080", "address the metrics endpoint binds to")
	flag.StringVar(&probeAddr, "health-probe-bind-address", ":8081", "address the health probe endpoints bind to")
	flag.StringVar(&privateIssuerName, "private-issuer-name", "wecert-private-ca", "ClusterIssuer behind issuer: private")
	flag.StringVar(&acmeIssuerName, "acme-issuer-name", "wecert-acme", "ClusterIssuer behind issuer: acme")
	flag.StringVar(&consoleAddr, "console-bind-address", ":8082", "address the console binds to")
	flag.StringVar(&consoleTokenFile, "console-token-file", "", "file holding the console token. The console is off when it is empty")
	flag.StringVar(&rootCANamespace, "root-ca-namespace", "cert-manager", "namespace of the Secret holding the private root CA")
	flag.StringVar(&rootCASecretName, "root-ca-secret", "wecert-root-ca", "name of the Secret holding the private root CA")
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
		Client:            mgr.GetClient(),
		Secrets:           secrets,
		Scheme:            scheme,
		PrivateIssuerName: privateIssuerName,
		ACMEIssuerName:    acmeIssuerName,
		Recorder:          mgr.GetEventRecorder("wecert-k8s"),
	}
	if err := r.SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "could not set up the controller")
		os.Exit(1)
	}
	issuers := &controller.IssuerReconciler{
		Client:            mgr.GetClient(),
		PrivateIssuerName: privateIssuerName,
		ACMEIssuerName:    acmeIssuerName,
	}
	if err := issuers.SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "could not set up the issuer controller")
		os.Exit(1)
	}
	metrics.SetBuildInfo(version)
	if err := setupConsole(mgr, console.Options{
		BindAddress:       consoleAddr,
		Token:             readConsoleToken(setupLog, consoleTokenFile),
		Cached:            mgr.GetClient(),
		Direct:            secrets,
		PrivateIssuerName: privateIssuerName,
		ACMEIssuerName:    acmeIssuerName,
		RootCANamespace:   rootCANamespace,
		RootCASecretName:  rootCASecretName,
		Log:               mgr.GetLogger().WithName("console"),
	}); err != nil {
		setupLog.Error(err, "could not set up the console")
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
		"version", version, "privateIssuer", privateIssuerName, "acmeIssuer", acmeIssuerName,
		"console", consoleTokenFile != "")
	if err := mgr.Start(ctrl.SetupSignalHandler()); err != nil {
		setupLog.Error(err, "manager exited")
		os.Exit(1)
	}
}

// readConsoleToken reads the console token. An empty path means the console is off.
// It exits the program when the token is too short: a short token protects nothing.
func readConsoleToken(log interface {
	Info(msg string, keysAndValues ...any)
	Error(err error, msg string, keysAndValues ...any)
}, path string) string {
	if path == "" {
		return ""
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		log.Error(err, "could not read the console token", "path", path)
		os.Exit(1)
	}
	token := strings.TrimSpace(string(raw))
	if len(token) < minConsoleTokenLength {
		log.Error(fmt.Errorf("token is %d characters long", len(token)), "the console token must have at least "+fmt.Sprint(minConsoleTokenLength)+" characters", "path", path)
		os.Exit(1)
	}
	return token
}

// setupConsole starts the console with the manager when a token is configured.
func setupConsole(mgr ctrl.Manager, opts console.Options) error {
	if opts.Token == "" {
		return nil
	}
	return mgr.Add(manager.RunnableFunc(console.New(opts).Start))
}
