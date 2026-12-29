//go:build envtest

package controller

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"

	"github.com/JerryZ529/wecert-k8s/api/v1alpha1"
	"github.com/JerryZ529/wecert-k8s/internal/controller/certmanager"
)

// certManagerCRDsURL is pinned so the schema the test runs against does not move.
const certManagerCRDsURL = "https://github.com/cert-manager/cert-manager/releases/download/v1.21.4/cert-manager.crds.yaml"

// TestEnvtestDomainCertificate runs the controller against a real API server,
// so the CRD schema, the CEL rules, owner references and the status
// subresource are all exercised for real.
func TestEnvtestDomainCertificate(t *testing.T) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Skip("set KUBEBUILDER_ASSETS to run this test against a local API server")
	}

	crds := t.TempDir()
	download(t, certManagerCRDsURL, filepath.Join(crds, "cert-manager.crds.yaml"))
	env := &envtest.Environment{CRDDirectoryPaths: []string{filepath.Join("..", "..", "config", "crd", "bases"), crds}}
	cfg, err := env.Start()
	if err != nil {
		t.Fatalf("start the test API server: %v", err)
	}
	t.Cleanup(func() { _ = env.Stop() })

	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := v1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	c, err := client.New(cfg, client.Options{Scheme: scheme})
	if err != nil {
		t.Fatalf("create client: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "wecert-test"}}
	if err := c.Create(ctx, ns); err != nil {
		t.Fatalf("create namespace: %v", err)
	}
	issuer := clusterIssuer("wecert-private-ca", "CA", true, false, "")
	status := issuer.Object["status"]
	if err := c.Create(ctx, issuer); err != nil {
		t.Fatalf("create ClusterIssuer: %v", err)
	}
	// Status is a subresource: the API server drops it on create, so it is set separately.
	issuer.Object["status"] = status
	if err := c.Status().Update(ctx, issuer); err != nil {
		t.Fatalf("set the status of the ClusterIssuer: %v", err)
	}

	dc := &v1alpha1.DomainCertificate{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: ns.Name},
		Spec:       v1alpha1.DomainCertificateSpec{Issuer: v1alpha1.IssuerPrivate, DNSNames: []string{"web.wecert-test.svc"}},
	}
	if err := c.Create(ctx, dc); err != nil {
		t.Fatalf("create DomainCertificate: %v", err)
	}

	r := &DomainCertificateReconciler{
		Client:            c,
		Secrets:           c,
		PrivateIssuerName: "wecert-private-ca",
		ACMEIssuerName:    "wecert-acme",
		Recorder:          events.NewFakeRecorder(16),
	}
	if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Namespace: ns.Name, Name: "web"}}); err != nil {
		t.Fatalf("Reconcile() error = %v", err)
	}

	// The Certificate was admitted by cert-manager's schema and owned by the DomainCertificate.
	cert, err := certmanager.GetCertificate(ctx, c, ns.Name, "web")
	if err != nil {
		t.Fatalf("get Certificate: %v", err)
	}
	if owner := metav1.GetControllerOf(cert); owner == nil || owner.Kind != "DomainCertificate" {
		t.Errorf("Certificate owner = %+v, want the DomainCertificate", owner)
	}

	// The status went through the status subresource.
	var got v1alpha1.DomainCertificate
	if err := c.Get(ctx, client.ObjectKeyFromObject(dc), &got); err != nil {
		t.Fatalf("get DomainCertificate: %v", err)
	}
	if cond := readyCondition(t, &got); cond.Reason != v1alpha1.ReasonIssuing {
		t.Errorf("Ready = %s/%s, want False/Issuing", cond.Status, cond.Reason)
	}

	// The CRD rejects what Let's Encrypt cannot issue.
	clientCert := dc.DeepCopy()
	clientCert.ResourceVersion = ""
	clientCert.Name = "client"
	clientCert.Spec = v1alpha1.DomainCertificateSpec{
		Issuer:   v1alpha1.IssuerACME,
		DNSNames: []string{"example.com"},
		Usages:   []v1alpha1.KeyUsage{v1alpha1.UsageClientAuth},
	}
	if err := c.Create(ctx, clientCert); !apierrors.IsInvalid(err) {
		t.Errorf("creating an ACME client certificate should be rejected by the CRD, err = %v", err)
	}
}

// download saves a fixed, versioned URL to path. The URL is a constant, so it
// cannot be pointed at another host.
func download(t *testing.T, url, path string) {
	t.Helper()
	res, err := http.Get(url) //nolint:noctx // The URL is a constant and the client is closed below.
	if err != nil {
		t.Fatalf("download %s: %v", url, err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("download %s: status %s", url, res.Status)
	}
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatalf("read %s: %v", url, err)
	}
	if err := os.WriteFile(path, body, 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}
