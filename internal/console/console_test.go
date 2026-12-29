package console

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/JerryZ529/wecert-k8s/api/v1alpha1"
)

const token = "a-console-token-of-at-least-16-characters"

// newTestServer returns a console in front of a fake cluster.
func newTestServer(t *testing.T, objects ...client.Object) (*httptest.Server, client.Client) {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := v1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).Build()
	console := New(Options{
		Token:             token,
		Cached:            c,
		Direct:            c,
		PrivateIssuerName: "wecert-private-ca",
		ACMEIssuerName:    "wecert-acme",
		RootCANamespace:   "cert-manager",
		RootCASecretName:  "wecert-root-ca",
	})
	server := httptest.NewServer(console.handler())
	t.Cleanup(server.Close)
	return server, c
}

func caIssuer(name string, ready bool) *unstructured.Unstructured {
	issuer := unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "cert-manager.io/v1", "kind": "ClusterIssuer",
		"metadata": map[string]any{"name": name},
		"spec":     map[string]any{"ca": map[string]any{"secretName": "wecert-root-ca"}},
	}}
	if ready {
		issuer.Object["status"] = map[string]any{"conditions": []any{map[string]any{
			"type": "Ready", "status": "True", "reason": "Ready", "message": "Signed certificate request",
		}}}
	}
	return &issuer
}

func domainCertificate(name string) *v1alpha1.DomainCertificate {
	return &v1alpha1.DomainCertificate{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"},
		Spec:       v1alpha1.DomainCertificateSpec{DNSNames: []string{"demo.internal.example.com"}, Issuer: v1alpha1.IssuerPrivate},
	}
}

// readyCertificate is a DomainCertificate whose certificate has been issued.
func readyCertificate(name string) *v1alpha1.DomainCertificate {
	notAfter := metav1.NewTime(time.Date(2027, 3, 29, 2, 43, 34, 0, time.UTC))
	dc := domainCertificate(name)
	dc.Status = v1alpha1.DomainCertificateStatus{
		Conditions: []metav1.Condition{{
			Type: v1alpha1.ConditionReady, Status: metav1.ConditionTrue, Reason: v1alpha1.ReasonReady,
			Message: "Certificate is issued and stored in Secret " + name + "-tls",
		}},
		SecretName:  name + "-tls",
		IssuerRef:   &v1alpha1.IssuerRef{Group: "cert-manager.io", Kind: "ClusterIssuer", Name: "wecert-private-ca"},
		NotAfter:    &notAfter,
		RenewalTime: &[]metav1.Time{metav1.NewTime(time.Date(2027, 2, 27, 2, 43, 34, 0, time.UTC))}[0],
	}
	return dc
}

// selfSigned returns a PEM certificate for dnsName, signed by "wecert-k8s Root CA".
func selfSigned(t *testing.T, dnsName string) []byte {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "wecert-k8s Root CA"},
		DNSNames:     []string{dnsName},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().AddDate(1, 0, 0),
		IsCA:         true,
		KeyUsage:     x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

// request performs a request against the console and returns the response and its body.
func request(t *testing.T, method, url, credential, body string) (*http.Response, string) {
	t.Helper()
	req, err := http.NewRequest(method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if credential != "" {
		req.Header.Set("Authorization", "Bearer "+credential)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res, string(data)
}

func TestAPIRequiresTheToken(t *testing.T) {
	server, _ := newTestServer(t)
	url := server.URL + "/api/inventory"

	for name, credential := range map[string]string{"no token": "", "wrong token": "not-the-token"} {
		if res, _ := request(t, http.MethodGet, url, credential, ""); res.StatusCode != http.StatusUnauthorized {
			t.Errorf("with %s: status = %d, want 401", name, res.StatusCode)
		}
	}
	if res, _ := request(t, http.MethodGet, url, token, ""); res.StatusCode != http.StatusOK {
		t.Errorf("with the token in the Authorization header: status = %d, want 200", res.StatusCode)
	}

	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Wecert-Token", token)
	if res, err := server.Client().Do(req); err != nil || res.StatusCode != http.StatusOK {
		t.Errorf("with the token in the X-Wecert-Token header: status = %v, err = %v, want 200", res, err)
	}
}

func TestInventory(t *testing.T) {
	server, _ := newTestServer(t, readyCertificate("demo"), caIssuer("wecert-private-ca", true))

	res, body := request(t, http.MethodGet, server.URL+"/api/inventory", token, "")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, body = %s", res.StatusCode, body)
	}
	var inventory inventoryData
	if err := json.Unmarshal([]byte(body), &inventory); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(inventory.DomainCertificates) != 1 {
		t.Fatalf("DomainCertificates = %+v, want one", inventory.DomainCertificates)
	}
	certificate := inventory.DomainCertificates[0]
	if !certificate.Ready || certificate.Reason != v1alpha1.ReasonReady || certificate.SecretName != "demo-tls" ||
		certificate.IssuerName != "wecert-private-ca" || certificate.NotAfter != "2027-03-29T02:43:34Z" ||
		len(certificate.DNSNames) != 1 || len(inventory.Issuers) != 2 {
		t.Errorf("inventory = %+v", inventory)
	}
	if private := inventory.Issuers[0]; !private.Ready || private.Type != "CA" || private.Kind != "private" {
		t.Errorf("private issuer = %+v", private)
	}
	if acme := inventory.Issuers[1]; acme.Ready || acme.Type != "missing" || acme.Kind != "acme" {
		t.Errorf("the missing ACME issuer should be reported as not ready: %+v", acme)
	}
}

func TestDetail(t *testing.T) {
	now := metav1.Now()
	events := []client.Object{
		&corev1.Event{ObjectMeta: metav1.ObjectMeta{Name: "demo.17", Namespace: "default"},
			InvolvedObject: corev1.ObjectReference{Kind: "DomainCertificate", Namespace: "default", Name: "demo"},
			Reason:         "ClientCertNeedsPrivateCA", Message: "Refusing: use issuer private", LastTimestamp: now},
		&corev1.Event{ObjectMeta: metav1.ObjectMeta{Name: "demo.18", Namespace: "default"},
			InvolvedObject: corev1.ObjectReference{Kind: "Certificate", Namespace: "default", Name: "demo"},
			Reason:         "Issuing", Message: "The certificate has been successfully issued", LastTimestamp: now},
		&corev1.Event{ObjectMeta: metav1.ObjectMeta{Name: "other.1", Namespace: "default"},
			InvolvedObject: corev1.ObjectReference{Kind: "DomainCertificate", Namespace: "default", Name: "other"},
			Reason:         "Unrelated", Message: "not about demo", LastTimestamp: now},
		&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "demo-tls", Namespace: "default"},
			Data: map[string][]byte{"tls.crt": selfSigned(t, "demo.internal.example.com"), "tls.key": []byte("not read")}},
	}
	server, _ := newTestServer(t, append([]client.Object{readyCertificate("demo")}, events...)...)

	res, body := request(t, http.MethodGet, server.URL+"/api/domaincertificates/default/demo", token, "")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, body = %s", res.StatusCode, body)
	}
	var detail detailView
	if err := json.Unmarshal([]byte(body), &detail); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !detail.SecretPresent || detail.Certificate == nil {
		t.Fatalf("the certificate should be read from the Secret: %+v", detail)
	}
	if detail.Certificate.Issuer != "CN=wecert-k8s Root CA" || len(detail.Certificate.DNSNames) != 1 || detail.Certificate.Serial != "1" {
		t.Errorf("certificate = %+v", detail.Certificate)
	}
	if strings.Contains(body, "not read") {
		t.Error("the private key must never be returned")
	}
	if len(detail.Events) != 2 {
		t.Errorf("events = %+v, want the two events about demo and none about other objects", detail.Events)
	}
	if detail.Events[0].Reason != "Issuing" && detail.Events[1].Reason != "Issuing" {
		t.Error("the events of the cert-manager Certificate should be included too")
	}

	if res, _ := request(t, http.MethodGet, server.URL+"/api/domaincertificates/default/missing", token, ""); res.StatusCode != http.StatusNotFound {
		t.Errorf("an unknown DomainCertificate: status = %d, want 404", res.StatusCode)
	}
}

func TestCreate(t *testing.T) {
	server, c := newTestServer(t)
	body := `{"namespace":"default","name":"web","dnsNames":["web.internal.example.com","*.web.internal.example.com"],"issuer":"private","usages":["client auth"]}`

	res, response := request(t, http.MethodPost, server.URL+"/api/domaincertificates", token, body)
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("status = %d, body = %s", res.StatusCode, response)
	}
	created := &v1alpha1.DomainCertificate{}
	if err := c.Get(context.Background(), client.ObjectKey{Namespace: "default", Name: "web"}, created); err != nil {
		t.Fatalf("the DomainCertificate should exist: %v", err)
	}
	if len(created.Spec.DNSNames) != 2 || created.Spec.Issuer != v1alpha1.IssuerPrivate || len(created.Spec.Usages) != 1 {
		t.Errorf("created spec = %+v", created.Spec)
	}

	for name, invalid := range map[string]string{
		"no dnsName":   `{"namespace":"default","name":"web","dnsNames":[],"issuer":"private"}`,
		"bad duration": `{"namespace":"default","name":"web","dnsNames":["a.internal"],"issuer":"private","duration":"90d"}`,
	} {
		if res, _ := request(t, http.MethodPost, server.URL+"/api/domaincertificates", token, invalid); res.StatusCode != http.StatusBadRequest {
			t.Errorf("%s: status = %d, want 400", name, res.StatusCode)
		}
	}
	if res, _ := request(t, http.MethodPost, server.URL+"/api/domaincertificates", token, `{not json`); res.StatusCode != http.StatusBadRequest {
		t.Errorf("invalid JSON: status = %d, want 400", res.StatusCode)
	}
}

func TestDelete(t *testing.T) {
	server, c := newTestServer(t, readyCertificate("demo"))

	if res, _ := request(t, http.MethodDelete, server.URL+"/api/domaincertificates/default/demo", token, ""); res.StatusCode != http.StatusNoContent {
		t.Errorf("status = %d, want 204", res.StatusCode)
	}
	err := c.Get(context.Background(), client.ObjectKey{Namespace: "default", Name: "demo"}, &v1alpha1.DomainCertificate{})
	if !apierrors.IsNotFound(err) {
		t.Errorf("the DomainCertificate should be deleted, err = %v", err)
	}
	if res, _ := request(t, http.MethodDelete, server.URL+"/api/domaincertificates/default/demo", token, ""); res.StatusCode != http.StatusNotFound {
		t.Errorf("deleting twice: status = %d, want 404", res.StatusCode)
	}
}

func TestRootCA(t *testing.T) {
	rootCA := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "wecert-root-ca", Namespace: "cert-manager"},
		Data: map[string][]byte{"ca.crt": selfSigned(t, "wecert-k8s Root CA")}}

	server, _ := newTestServer(t, rootCA)
	res, body := request(t, http.MethodGet, server.URL+"/api/root-ca", token, "")
	if res.StatusCode != http.StatusOK || !strings.HasPrefix(body, "-----BEGIN CERTIFICATE-----") ||
		res.Header.Get("Content-Disposition") != `attachment; filename="wecert-root-ca.crt"` {
		t.Errorf("status = %d, disposition = %q, body = %q", res.StatusCode, res.Header.Get("Content-Disposition"), body)
	}

	server, _ = newTestServer(t)
	if res, _ := request(t, http.MethodGet, server.URL+"/api/root-ca", token, ""); res.StatusCode != http.StatusNotFound {
		t.Errorf("without a root CA: status = %d, want 404", res.StatusCode)
	}
}

func TestPageAndSnapshot(t *testing.T) {
	server, _ := newTestServer(t, readyCertificate("demo"))

	res, body := request(t, http.MethodGet, server.URL+"/console", "", "")
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "const SNAPSHOT = null;") ||
		!strings.Contains(res.Header.Get("Content-Security-Policy"), "frame-ancestors 'none'") {
		t.Errorf("the live page: status = %d, CSP = %q", res.StatusCode, res.Header.Get("Content-Security-Policy"))
	}
	if strings.Contains(body, "demo.internal.example.com") {
		t.Error("the live page must not contain cluster data: the browser fetches it with the token")
	}

	if res, _ := request(t, http.MethodGet, server.URL+"/console?snapshot=1", "", ""); res.StatusCode != http.StatusUnauthorized {
		t.Errorf("a snapshot without the token: status = %d, want 401", res.StatusCode)
	}
	res, body = request(t, http.MethodGet, server.URL+"/console?snapshot=1", token, "")
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "demo.internal.example.com") || !strings.Contains(body, `"domainCertificates"`) {
		t.Errorf("the snapshot should embed the data: status = %d", res.StatusCode)
	}
	if strings.Contains(body, snapshotPlaceholder) {
		t.Error("the placeholder must be replaced")
	}

	if res, _ := request(t, http.MethodGet, server.URL+"/", "", ""); res.StatusCode != http.StatusFound || res.Header.Get("Location") != "/console" {
		t.Errorf("the root should redirect to the console: status = %d, location = %q", res.StatusCode, res.Header.Get("Location"))
	}
}
