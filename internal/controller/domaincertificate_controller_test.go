package controller

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	controllermetrics "sigs.k8s.io/controller-runtime/pkg/metrics"

	"github.com/JerryZ529/wecert-k8s/api/v1alpha1"
	"github.com/JerryZ529/wecert-k8s/internal/controller/certmanager"
	"github.com/JerryZ529/wecert-k8s/internal/metrics"
)

const (
	testNamespace  = "prod"
	testName       = "web"
	privateIssuer  = "wecert-private-ca"
	acmeIssuerName = "wecert-acme"
)

// harness is a fake client plus counters for the writes the controller makes.
type harness struct {
	client             client.Client
	recorder           *events.FakeRecorder
	certificateUpdates int
	statusUpdates      int
}

func testScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	s := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(s); err != nil {
		t.Fatal(err)
	}
	if err := v1alpha1.AddToScheme(s); err != nil {
		t.Fatal(err)
	}
	return s
}

func newHarness(t *testing.T, objects ...client.Object) *harness {
	t.Helper()
	h := &harness{recorder: events.NewFakeRecorder(16)}
	h.client = fake.NewClientBuilder().
		WithScheme(testScheme(t)).
		WithStatusSubresource(&v1alpha1.DomainCertificate{}).
		WithObjects(objects...).
		WithInterceptorFuncs(interceptor.Funcs{
			Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
				if obj.GetObjectKind().GroupVersionKind().Kind == certmanager.KindCertificate {
					h.certificateUpdates++
				}
				return c.Update(ctx, obj, opts...)
			},
			SubResourceUpdate: func(ctx context.Context, c client.Client, subResourceName string, obj client.Object, opts ...client.SubResourceUpdateOption) error {
				h.statusUpdates++
				return c.SubResource(subResourceName).Update(ctx, obj, opts...)
			},
		}).
		Build()
	return h
}

func (h *harness) reconcile(t *testing.T, dc *v1alpha1.DomainCertificate) ctrl.Result {
	t.Helper()
	r := &DomainCertificateReconciler{
		Client:            h.client,
		Secrets:           h.client,
		PrivateIssuerName: privateIssuer,
		ACMEIssuerName:    acmeIssuerName,
		Recorder:          h.recorder,
	}
	result, err := r.Reconcile(context.Background(), ctrl.Request{
		NamespacedName: types.NamespacedName{Namespace: dc.Namespace, Name: dc.Name},
	})
	if err != nil {
		t.Fatalf("Reconcile() error = %v", err)
	}
	return result
}

func newDomainCertificate(issuer v1alpha1.IssuerKind, names ...string) *v1alpha1.DomainCertificate {
	dc := domainCertificateWith(issuer, names...)
	dc.UID = "domaincertificate-uid"
	return dc
}

// clusterIssuer builds a ClusterIssuer of the given kind with a Ready condition.
func clusterIssuer(name, kind string, ready, dns01 bool, profile string) *unstructured.Unstructured {
	u := certmanager.NewClusterIssuer()
	u.SetName(name)
	spec := map[string]any{}
	switch kind {
	case "CA":
		spec["ca"] = map[string]any{"secretName": "wecert-root-ca"}
	case "ACME":
		acme := map[string]any{"server": "https://acme-staging-v02.api.letsencrypt.org/directory"}
		if profile != "" {
			acme["profile"] = profile
		}
		solvers := []any{}
		if dns01 {
			solvers = append(solvers, map[string]any{"dns01": map[string]any{
				"webhook": map[string]any{"groupName": "acme.dnspod.com", "solverName": "dnspod"},
			}})
		}
		acme["solvers"] = solvers
		spec["acme"] = acme
	case "SelfSigned":
		spec["selfSigned"] = map[string]any{}
	}
	u.Object["spec"] = spec
	status := "False"
	if ready {
		status = "True"
	}
	u.Object["status"] = map[string]any{"conditions": []any{map[string]any{
		"type":               certmanager.ConditionTypeReady,
		"status":             status,
		"reason":             "Ready",
		"message":            "Signed certificate request",
		"lastTransitionTime": "2026-12-28T10:00:00Z",
	}}}
	return u
}

func getDomainCertificate(t *testing.T, h *harness, dc *v1alpha1.DomainCertificate) *v1alpha1.DomainCertificate {
	t.Helper()
	got := &v1alpha1.DomainCertificate{}
	key := types.NamespacedName{Namespace: dc.Namespace, Name: dc.Name}
	if err := h.client.Get(context.Background(), key, got); err != nil {
		t.Fatalf("get DomainCertificate: %v", err)
	}
	return got
}

// readyCondition returns the Ready condition, failing when it is missing.
func readyCondition(t *testing.T, dc *v1alpha1.DomainCertificate) *metav1.Condition {
	t.Helper()
	cond := meta.FindStatusCondition(dc.Status.Conditions, v1alpha1.ConditionReady)
	if cond == nil {
		t.Fatalf("DomainCertificate %s has no Ready condition: %+v", dc.Name, dc.Status)
	}
	return cond
}

func wantReason(t *testing.T, h *harness, dc *v1alpha1.DomainCertificate, status metav1.ConditionStatus, reason string) {
	t.Helper()
	cond := readyCondition(t, getDomainCertificate(t, h, dc))
	if cond.Status != status || cond.Reason != reason {
		t.Errorf("Ready = %s/%s (%s), want %s/%s", cond.Status, cond.Reason, cond.Message, status, reason)
	}
}

func getCertificate(t *testing.T, h *harness, dc *v1alpha1.DomainCertificate) (*unstructured.Unstructured, certmanager.CertificateSpec) {
	t.Helper()
	cert, err := certmanager.GetCertificate(context.Background(), h.client, dc.Namespace, dc.Name)
	if err != nil {
		t.Fatalf("get Certificate: %v", err)
	}
	spec, err := certmanager.ParseCertificateSpec(cert)
	if err != nil {
		t.Fatalf("parse Certificate: %v", err)
	}
	return cert, spec
}

func ownerReferencesFor(dc *v1alpha1.DomainCertificate) []metav1.OwnerReference {
	return (&DomainCertificateReconciler{}).ownerReferences(dc)
}

// ownedCertificate returns a Certificate owned by dc, with the given spec.
func ownedCertificate(t *testing.T, dc *v1alpha1.DomainCertificate, spec certmanager.CertificateSpec) *unstructured.Unstructured {
	t.Helper()
	cert, err := certmanager.BuildCertificate(dc.Namespace, dc.Name, spec, ownerReferencesFor(dc))
	if err != nil {
		t.Fatal(err)
	}
	return cert
}

func TestReconcileCreatesCertificateAndReportsIssuing(t *testing.T) {
	dc := newDomainCertificate(v1alpha1.IssuerPrivate, "example.com", "www.example.com")
	h := newHarness(t, dc, clusterIssuer(privateIssuer, "CA", true, false, ""))

	h.reconcile(t, dc)

	cert, spec := getCertificate(t, h, dc)
	if spec.SecretName != "web-tls" || len(spec.DNSNames) != 2 || spec.IssuerRef.Name != privateIssuer {
		t.Errorf("Certificate spec = %+v", spec)
	}
	owner := metav1.GetControllerOf(cert)
	if owner == nil || owner.Kind != "DomainCertificate" || owner.Name != dc.Name || owner.UID != dc.UID {
		t.Errorf("Certificate owner = %+v, want this DomainCertificate", owner)
	}

	got := getDomainCertificate(t, h, dc)
	cond := readyCondition(t, got)
	if cond.Status != metav1.ConditionFalse || cond.Reason != v1alpha1.ReasonIssuing {
		t.Errorf("Ready = %s/%s, want False/Issuing while cert-manager has not issued yet", cond.Status, cond.Reason)
	}
	if got.Status.SecretName != "web-tls" || got.Status.IssuerRef == nil || got.Status.IssuerRef.Name != privateIssuer {
		t.Errorf("status = %+v", got.Status)
	}
	if got.Status.ObservedGeneration != dc.Generation {
		t.Errorf("ObservedGeneration = %d, want %d", got.Status.ObservedGeneration, dc.Generation)
	}
}

func TestReconcileIssuerMissing(t *testing.T) {
	dc := newDomainCertificate(v1alpha1.IssuerPrivate, "example.com")
	h := newHarness(t, dc)

	result := h.reconcile(t, dc)

	wantReason(t, h, dc, metav1.ConditionFalse, v1alpha1.ReasonIssuerNotReady)
	if result.RequeueAfter != issuerNotReadyRequeue {
		t.Errorf("RequeueAfter = %s, want %s", result.RequeueAfter, issuerNotReadyRequeue)
	}
	if _, err := certmanager.GetCertificate(context.Background(), h.client, testNamespace, testName); !apierrors.IsNotFound(err) {
		t.Errorf("no Certificate should be created without an issuer, err = %v", err)
	}
}

func TestReconcileIssuerNotReadyYet(t *testing.T) {
	dc := newDomainCertificate(v1alpha1.IssuerACME, "example.com")
	h := newHarness(t, dc, clusterIssuer(acmeIssuerName, "ACME", false, true, ""))

	result := h.reconcile(t, dc)

	wantReason(t, h, dc, metav1.ConditionFalse, v1alpha1.ReasonIssuerNotReady)
	if result.RequeueAfter != issuerNotReadyRequeue {
		t.Errorf("RequeueAfter = %s, want %s", result.RequeueAfter, issuerNotReadyRequeue)
	}
}

func TestReconcileIssuerMismatch(t *testing.T) {
	// issuer: private needs a CA issuer; an ACME issuer cannot serve it.
	dc := newDomainCertificate(v1alpha1.IssuerPrivate, "example.com")
	h := newHarness(t, dc, clusterIssuer(privateIssuer, "ACME", true, true, ""))

	result := h.reconcile(t, dc)

	wantReason(t, h, dc, metav1.ConditionFalse, v1alpha1.ReasonIssuerMismatch)
	if result.RequeueAfter != 0 {
		t.Errorf("a mismatched issuer should not be retried until something changes, got %+v", result)
	}
	select {
	case event := <-h.recorder.Events:
		if !strings.Contains(event, v1alpha1.ReasonIssuerMismatch) {
			t.Errorf("event = %q, want it to mention %s", event, v1alpha1.ReasonIssuerMismatch)
		}
	default:
		t.Error("expected a warning event")
	}
}

func TestReconcileACMERefusesWhatItCannotIssue(t *testing.T) {
	tests := []struct {
		name   string
		dc     *v1alpha1.DomainCertificate
		issuer *unstructured.Unstructured
		reason string
	}{
		{"client certificate", withUsageACME(v1alpha1.UsageClientAuth, "example.com"), clusterIssuer(acmeIssuerName, "ACME", true, true, ""), v1alpha1.ReasonClientCertNeedsPrivateCA},
		{"wildcard without DNS-01", newDomainCertificate(v1alpha1.IssuerACME, "*.example.com"), clusterIssuer(acmeIssuerName, "ACME", true, false, ""), v1alpha1.ReasonWildcardNeedsDNS01},
		{"too many names for tlsserver", manyNamesACME(), clusterIssuer(acmeIssuerName, "ACME", true, true, "tlsserver"), v1alpha1.ReasonTooManyNamesForProfile},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t, tt.dc, tt.issuer)

			h.reconcile(t, tt.dc)

			wantReason(t, h, tt.dc, metav1.ConditionFalse, tt.reason)
			if _, err := certmanager.GetCertificate(context.Background(), h.client, testNamespace, testName); !apierrors.IsNotFound(err) {
				t.Errorf("no Certificate should be created, err = %v", err)
			}
		})
	}
}

func TestReconcileACMEWildcardWithDNS01(t *testing.T) {
	dc := newDomainCertificate(v1alpha1.IssuerACME, "*.example.com", "example.com")
	h := newHarness(t, dc, clusterIssuer(acmeIssuerName, "ACME", true, true, ""))

	h.reconcile(t, dc)

	_, spec := getCertificate(t, h, dc)
	if spec.IssuerRef.Name != acmeIssuerName || spec.Duration != "" || spec.RenewBefore != "" {
		t.Errorf("Certificate spec = %+v, want the ACME issuer and no lifetime", spec)
	}
}

func TestReconcileMirrorsCertificateStatus(t *testing.T) {
	dc := newDomainCertificate(v1alpha1.IssuerPrivate, "example.com")
	cert := ownedCertificate(t, dc, desiredCertificateSpec(dc, privateIssuer))
	cert.Object["status"] = map[string]any{
		"conditions": []any{map[string]any{
			"type": certmanager.ConditionTypeReady, "status": "True", "reason": "Ready", "message": "Certificate is up to date and has not expired",
		}},
		"notAfter":    "2027-03-28T10:00:00Z",
		"renewalTime": "2027-02-26T10:00:00Z",
	}
	h := newHarness(t, dc, clusterIssuer(privateIssuer, "CA", true, false, ""), cert)

	h.reconcile(t, dc)

	got := getDomainCertificate(t, h, dc)
	cond := readyCondition(t, got)
	if cond.Status != metav1.ConditionTrue || cond.Reason != v1alpha1.ReasonReady {
		t.Errorf("Ready = %s/%s, want True/Ready", cond.Status, cond.Reason)
	}
	if got.Status.NotAfter == nil || !got.Status.NotAfter.Time.Equal(time.Date(2027, 3, 28, 10, 0, 0, 0, time.UTC)) {
		t.Errorf("NotAfter = %v", got.Status.NotAfter)
	}
	if got.Status.RenewalTime == nil || !got.Status.RenewalTime.Time.Equal(time.Date(2027, 2, 26, 10, 0, 0, 0, time.UTC)) {
		t.Errorf("RenewalTime = %v", got.Status.RenewalTime)
	}
	if got.Status.LastFailureTime != nil {
		t.Errorf("LastFailureTime = %v, want none", got.Status.LastFailureTime)
	}

	// A second pass over the same state must not write the status again.
	writes := h.statusUpdates
	h.reconcile(t, dc)
	if h.statusUpdates != writes {
		t.Errorf("status written again on an unchanged pass: %d -> %d", writes, h.statusUpdates)
	}
}

func TestReconcileMirrorsFailure(t *testing.T) {
	dc := newDomainCertificate(v1alpha1.IssuerPrivate, "example.com")
	cert := ownedCertificate(t, dc, desiredCertificateSpec(dc, privateIssuer))
	cert.Object["status"] = map[string]any{
		"conditions": []any{map[string]any{
			"type": certmanager.ConditionTypeReady, "status": "False", "reason": "Pending", "message": "Waiting for the certificate request to be signed",
		}},
		"lastFailureTime": "2026-12-28T09:00:00Z",
	}
	h := newHarness(t, dc, clusterIssuer(privateIssuer, "CA", true, false, ""), cert)

	h.reconcile(t, dc)

	got := getDomainCertificate(t, h, dc)
	cond := readyCondition(t, got)
	if cond.Status != metav1.ConditionFalse || cond.Reason != v1alpha1.ReasonCertificateNotReady {
		t.Errorf("Ready = %s/%s, want False/CertificateNotReady", cond.Status, cond.Reason)
	}
	if !strings.Contains(cond.Message, "Pending") {
		t.Errorf("message %q should carry cert-manager's reason", cond.Message)
	}
	if got.Status.LastFailureTime == nil || got.Status.NotAfter != nil {
		t.Errorf("status times = %+v", got.Status)
	}
}

func TestReconcileUpdatesDriftedCertificate(t *testing.T) {
	dc := newDomainCertificate(v1alpha1.IssuerPrivate, "example.com", "www.example.com")
	stale := desiredCertificateSpec(dc, privateIssuer)
	stale.DNSNames = []string{"old.example.com"}
	h := newHarness(t, dc, clusterIssuer(privateIssuer, "CA", true, false, ""), ownedCertificate(t, dc, stale))

	h.reconcile(t, dc)

	_, spec := getCertificate(t, h, dc)
	if !equality.Semantic.DeepEqual(spec.DNSNames, []string{"example.com", "www.example.com"}) {
		t.Errorf("DNSNames = %v, want the names the DomainCertificate asks for", spec.DNSNames)
	}
	if h.certificateUpdates != 1 {
		t.Errorf("Certificate updates = %d, want 1", h.certificateUpdates)
	}
}

func TestReconcileLeavesSatisfiedCertificateAlone(t *testing.T) {
	dc := newDomainCertificate(v1alpha1.IssuerPrivate, "example.com")
	cert := ownedCertificate(t, dc, desiredCertificateSpec(dc, privateIssuer))
	// What cert-manager's defaulting webhook and the API server leave behind.
	spec := cert.Object["spec"].(map[string]any)
	spec["privateKey"] = map[string]any{"rotationPolicy": "Always"}
	spec["usages"] = []any{"digital signature", "key encipherment", "server auth"}
	spec["revisionHistoryLimit"] = int64(1)
	h := newHarness(t, dc, clusterIssuer(privateIssuer, "CA", true, false, ""), cert)

	h.reconcile(t, dc)

	if h.certificateUpdates != 0 {
		t.Errorf("Certificate updates = %d, want 0: an up-to-date Certificate must not be rewritten", h.certificateUpdates)
	}
}

func TestReconcileRefusesForeignCertificate(t *testing.T) {
	dc := newDomainCertificate(v1alpha1.IssuerPrivate, "example.com")
	foreign, err := certmanager.BuildCertificate(testNamespace, testName, desiredCertificateSpec(dc, "someone-elses-issuer"), nil)
	if err != nil {
		t.Fatal(err)
	}
	h := newHarness(t, dc, clusterIssuer(privateIssuer, "CA", true, false, ""), foreign)

	h.reconcile(t, dc)

	wantReason(t, h, dc, metav1.ConditionFalse, v1alpha1.ReasonCertificateConflict)
	if h.certificateUpdates != 0 {
		t.Errorf("Certificate updates = %d, want 0: a Certificate this object does not own must not be changed", h.certificateUpdates)
	}
	_, spec := getCertificate(t, h, dc)
	if spec.IssuerRef.Name != "someone-elses-issuer" {
		t.Errorf("foreign Certificate was changed to issuer %q", spec.IssuerRef.Name)
	}
}

func TestReconcileAddsFinalizerBeforeIssuing(t *testing.T) {
	dc := newDomainCertificate(v1alpha1.IssuerPrivate, "example.com")
	h := newHarness(t, dc, clusterIssuer(privateIssuer, "CA", true, false, ""))

	h.reconcile(t, dc)

	if !controllerutil.ContainsFinalizer(getDomainCertificate(t, h, dc), finalizerName) {
		t.Errorf("the finalizer %s should be set before the Certificate is created", finalizerName)
	}
	if _, err := certmanager.GetCertificate(context.Background(), h.client, testNamespace, testName); err != nil {
		t.Errorf("the Certificate should still be created: %v", err)
	}
}

// deleting returns a DomainCertificate that is being deleted and still carries the finalizer.
func deleting(dc *v1alpha1.DomainCertificate) *v1alpha1.DomainCertificate {
	now := metav1.Now()
	dc.DeletionTimestamp = &now
	dc.Finalizers = []string{finalizerName}
	return dc
}

func TestFinalizeRemovesCertificateAndSecret(t *testing.T) {
	dc := deleting(newDomainCertificate(v1alpha1.IssuerPrivate, "example.com"))
	secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{
		Name:        "web-tls",
		Namespace:   testNamespace,
		Annotations: map[string]string{certificateNameAnnotation: testName},
	}}
	h := newHarness(t, dc, clusterIssuer(privateIssuer, "CA", true, false, ""),
		ownedCertificate(t, dc, desiredCertificateSpec(dc, privateIssuer)), secret)

	h.reconcile(t, dc)

	if _, err := certmanager.GetCertificate(context.Background(), h.client, testNamespace, testName); !apierrors.IsNotFound(err) {
		t.Errorf("the Certificate should be deleted, err = %v", err)
	}
	if err := h.client.Get(context.Background(), client.ObjectKeyFromObject(secret), &corev1.Secret{}); !apierrors.IsNotFound(err) {
		t.Errorf("the Secret cert-manager wrote should be deleted, err = %v", err)
	}
	// Without the finalizer the object can go away, and the fake client
	// removes it just like the API server does.
	if err := h.client.Get(context.Background(), client.ObjectKeyFromObject(dc), &v1alpha1.DomainCertificate{}); !apierrors.IsNotFound(err) {
		t.Errorf("once the finalizer is removed the DomainCertificate should be gone, err = %v", err)
	}
}

func TestFinalizeKeepsSecretsItDidNotIssue(t *testing.T) {
	dc := deleting(newDomainCertificate(v1alpha1.IssuerPrivate, "example.com"))
	foreign := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "web-tls", Namespace: testNamespace}}
	h := newHarness(t, dc, foreign)

	h.reconcile(t, dc)

	if err := h.client.Get(context.Background(), client.ObjectKeyFromObject(foreign), &corev1.Secret{}); err != nil {
		t.Errorf("a Secret without the cert-manager annotation must be kept: %v", err)
	}
}

// gaugeValue reads a gauge from the metrics registry by its labels.
func gaugeValue(t *testing.T, name string, labels map[string]string) (float64, bool) {
	t.Helper()
	families, err := controllermetrics.Registry.Gather()
	if err != nil {
		t.Fatalf("gather metrics: %v", err)
	}
	seen := []string{}
	for _, family := range families {
		if family.GetName() != name {
			continue
		}
		for _, metric := range family.GetMetric() {
			got := map[string]string{}
			for _, label := range metric.GetLabel() {
				got[label.GetName()] = label.GetValue()
			}
			seen = append(seen, fmt.Sprint(got))
			if equality.Semantic.DeepEqual(got, labels) {
				return metric.GetGauge().GetValue(), true
			}
		}
	}
	t.Logf("gauge %s with labels %v is not present; the registry holds: %v", name, labels, seen)
	return 0, false
}

func TestReconcilePublishesMetrics(t *testing.T) {
	dc := newDomainCertificate(v1alpha1.IssuerPrivate, "example.com")
	cert := ownedCertificate(t, dc, desiredCertificateSpec(dc, privateIssuer))
	cert.Object["status"] = map[string]any{
		"conditions": []any{map[string]any{
			"type": certmanager.ConditionTypeReady, "status": "True", "reason": "Ready", "message": "Certificate is up to date and has not expired",
		}},
		"notBefore":   "2026-12-29T10:00:00Z",
		"notAfter":    "2027-03-29T10:00:00Z",
		"renewalTime": "2027-02-27T10:00:00Z",
	}
	h := newHarness(t, dc, clusterIssuer(privateIssuer, "CA", true, false, ""), clusterIssuer(acmeIssuerName, "ACME", true, true, ""), cert)
	certificate := map[string]string{"namespace": testNamespace, "name": testName, "issuer": privateIssuer}
	t.Cleanup(func() { metrics.RemoveDomainCertificate(testNamespace, testName, privateIssuer) })

	h.reconcile(t, dc)

	ready, ok := gaugeValue(t, "wecert_k8s_domaincertificate_ready", map[string]string{
		"namespace": testNamespace, "name": testName, "issuer": privateIssuer, "reason": "Ready",
	})
	if !ok || ready != 1 {
		t.Errorf("ready metric = %v (present %t), want 1", ready, ok)
	}
	notAfter, ok := gaugeValue(t, "wecert_k8s_domaincertificate_not_after_timestamp_seconds", certificate)
	if want := float64(time.Date(2027, 3, 29, 10, 0, 0, 0, time.UTC).Unix()); !ok || notAfter != want {
		t.Errorf("not_after metric = %v (present %t), want %v", notAfter, ok, want)
	}
	renewal, ok := gaugeValue(t, "wecert_k8s_domaincertificate_renewal_timestamp_seconds", certificate)
	if want := float64(time.Date(2027, 2, 27, 10, 0, 0, 0, time.UTC).Unix()); !ok || renewal != want {
		t.Errorf("renewal metric = %v (present %t), want %v", renewal, ok, want)
	}

	// A refused request reports its reason, and no expiry, until it is issued.
	stored := getDomainCertificate(t, h, dc)
	stored.Spec.Usages = []v1alpha1.KeyUsage{v1alpha1.UsageClientAuth}
	stored.Spec.Issuer = v1alpha1.IssuerACME
	if err := h.client.Update(context.Background(), stored); err != nil {
		t.Fatal(err)
	}
	h.reconcile(t, dc)

	ready, ok = gaugeValue(t, "wecert_k8s_domaincertificate_ready", map[string]string{
		"namespace": testNamespace, "name": testName, "issuer": acmeIssuerName, "reason": v1alpha1.ReasonClientCertNeedsPrivateCA,
	})
	if !ok || ready != 0 {
		t.Errorf("ready metric = %v (present %t), want 0 with the refusal reason", ready, ok)
	}
	if _, ok := gaugeValue(t, "wecert_k8s_domaincertificate_not_after_timestamp_seconds", certificate); ok {
		t.Error("the not_after metric of the earlier issuer should be gone once the DomainCertificate changes issuer")
	}

	// Deleting the DomainCertificate removes its metrics.
	gone := deleting(newDomainCertificate(v1alpha1.IssuerACME, "example.com"))
	h = newHarness(t, gone, clusterIssuer(acmeIssuerName, "ACME", true, true, ""))
	metrics.PublishDomainCertificate(metrics.Certificate{Namespace: testNamespace, Name: testName, Issuer: acmeIssuerName, Reason: "Ready"})

	h.reconcile(t, gone)

	if _, ok := gaugeValue(t, "wecert_k8s_domaincertificate_ready", map[string]string{
		"namespace": testNamespace, "name": testName, "issuer": acmeIssuerName, "reason": "Ready",
	}); ok {
		t.Error("the metrics of a deleted DomainCertificate should be removed")
	}
}

func TestIssuerReconcilePublishesMetrics(t *testing.T) {
	issuer := clusterIssuer(privateIssuer, "CA", true, false, "")
	h := newHarness(t, issuer)
	r := &IssuerReconciler{Client: h.client, PrivateIssuerName: privateIssuer, ACMEIssuerName: acmeIssuerName}
	t.Cleanup(func() { metrics.RemoveIssuer(privateIssuer); metrics.RemoveIssuer(acmeIssuerName) })

	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: privateIssuer}}); err != nil {
		t.Fatal(err)
	}
	if value, ok := gaugeValue(t, "wecert_k8s_issuer_ready", map[string]string{"issuer": privateIssuer, "kind": "private"}); !ok || value != 1 {
		t.Errorf("issuer metric = %v (present %t), want 1 for a Ready issuer", value, ok)
	}

	// A missing issuer is reported as not ready, so that it can be alerted on.
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: acmeIssuerName}}); err != nil {
		t.Fatal(err)
	}
	if value, ok := gaugeValue(t, "wecert_k8s_issuer_ready", map[string]string{"issuer": acmeIssuerName, "kind": "acme"}); !ok || value != 0 {
		t.Errorf("issuer metric = %v (present %t), want 0 for a missing issuer", value, ok)
	}
}

func withUsageACME(usage v1alpha1.KeyUsage, names ...string) *v1alpha1.DomainCertificate {
	dc := newDomainCertificate(v1alpha1.IssuerACME, names...)
	dc.Spec.Usages = []v1alpha1.KeyUsage{usage}
	return dc
}

func manyNamesACME() *v1alpha1.DomainCertificate {
	names := make([]string, 26)
	for i := range names {
		names[i] = "host" + string(rune('a'+i)) + ".example.com"
	}
	return newDomainCertificate(v1alpha1.IssuerACME, names...)
}
