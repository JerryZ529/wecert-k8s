package controller

import (
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/JerryZ529/wecert-k8s/api/v1alpha1"
	"github.com/JerryZ529/wecert-k8s/internal/controller/certmanager"
)

func domainCertificateWith(issuer v1alpha1.IssuerKind, names ...string) *v1alpha1.DomainCertificate {
	return &v1alpha1.DomainCertificate{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "prod", UID: "1", Generation: 1},
		Spec:       v1alpha1.DomainCertificateSpec{Issuer: issuer, DNSNames: names},
	}
}

func caIssuer() *certmanager.ClusterIssuer {
	ci := &certmanager.ClusterIssuer{}
	ci.Spec.CA = &certmanager.CAIssuer{SecretName: "wecert-root-ca"}
	return ci
}

func acmeIssuerWith(profile string, dns01 bool) *certmanager.ClusterIssuer {
	ci := &certmanager.ClusterIssuer{}
	ci.Spec.ACME = &certmanager.ACMEIssuer{Server: "https://acme-staging-v02.api.letsencrypt.org/directory", Profile: profile}
	if dns01 {
		ci.Spec.ACME.Solvers = []certmanager.ChallengeSolver{{DNS01: map[string]any{"webhook": map[string]any{}}}}
	}
	return ci
}

func TestDesiredCertificateSpecDefaults(t *testing.T) {
	dc := domainCertificateWith(v1alpha1.IssuerPrivate, "example.com", "www.example.com")

	spec := desiredCertificateSpec(dc, "wecert-private-ca")

	if spec.SecretName != "web-tls" {
		t.Errorf("SecretName = %q, want web-tls", spec.SecretName)
	}
	if spec.PrivateKey == nil || spec.PrivateKey.Algorithm != "ECDSA" || spec.PrivateKey.Size != 256 || spec.PrivateKey.RotationPolicy != "Always" {
		t.Errorf("PrivateKey = %+v, want ECDSA 256 with rotation Always", spec.PrivateKey)
	}
	if spec.IssuerRef != (certmanager.IssuerReference{Group: "cert-manager.io", Kind: "ClusterIssuer", Name: "wecert-private-ca"}) {
		t.Errorf("IssuerRef = %+v", spec.IssuerRef)
	}
	if len(spec.Usages) != 0 {
		t.Errorf("Usages = %v, want none so cert-manager picks the server certificate usages", spec.Usages)
	}
	if spec.Duration != "" || spec.RenewBefore != "" || spec.CommonName != nil {
		t.Errorf("lifetime and common name should be empty by default, got duration=%q renewBefore=%q commonName=%v",
			spec.Duration, spec.RenewBefore, spec.CommonName)
	}
	if len(spec.DNSNames) != 2 || spec.DNSNames[0] != "example.com" {
		t.Errorf("DNSNames = %v", spec.DNSNames)
	}
}

func TestDesiredCertificateSpecPrivateSendsLifetime(t *testing.T) {
	dc := domainCertificateWith(v1alpha1.IssuerPrivate, "example.com")
	dc.Spec.SecretName = "web-tls"
	dc.Spec.CommonName = "example.com"
	dc.Spec.Duration = &metav1.Duration{Duration: 2160 * time.Hour}
	dc.Spec.RenewBefore = &metav1.Duration{Duration: 720 * time.Hour}
	dc.Spec.Usages = []v1alpha1.KeyUsage{v1alpha1.UsageClientAuth}
	dc.Spec.PrivateKey = &v1alpha1.PrivateKeySpec{Algorithm: v1alpha1.KeyAlgorithmRSA, Size: 4096}

	spec := desiredCertificateSpec(dc, "wecert-private-ca")

	if spec.Duration != (2160 * time.Hour).String() || spec.RenewBefore != (720 * time.Hour).String() {
		t.Errorf("lifetime = %q / %q, want the durations the spec asks for", spec.Duration, spec.RenewBefore)
	}
	if spec.CommonName == nil || *spec.CommonName != "example.com" {
		t.Errorf("CommonName = %v", spec.CommonName)
	}
	if len(spec.Usages) != 1 || spec.Usages[0] != "client auth" {
		t.Errorf("Usages = %v, want [client auth]", spec.Usages)
	}
	if spec.PrivateKey.Algorithm != "RSA" || spec.PrivateKey.Size != 4096 {
		t.Errorf("PrivateKey = %+v, want RSA 4096", spec.PrivateKey)
	}
}

func TestDesiredCertificateSpecACMELeavesLifetimeToCA(t *testing.T) {
	// The CRD rejects duration with issuer acme; the translation must not send it either.
	dc := domainCertificateWith(v1alpha1.IssuerACME, "example.com")
	dc.Spec.Duration = &metav1.Duration{Duration: 2160 * time.Hour}
	dc.Spec.RenewBefore = &metav1.Duration{Duration: 720 * time.Hour}

	spec := desiredCertificateSpec(dc, "wecert-acme")

	if spec.Duration != "" || spec.RenewBefore != "" {
		t.Errorf("duration=%q renewBefore=%q, want both empty so cert-manager renews on the real lifetime", spec.Duration, spec.RenewBefore)
	}
}

func TestKeyAlgorithmAndSizeDefaults(t *testing.T) {
	algorithm, size, err := keyAlgorithmAndSize(&v1alpha1.PrivateKeySpec{Algorithm: v1alpha1.KeyAlgorithmRSA})
	if err != nil || algorithm != v1alpha1.KeyAlgorithmRSA || size != 2048 {
		t.Errorf("RSA default = %s %d %v, want RSA 2048", algorithm, size, err)
	}
	if _, _, err := keyAlgorithmAndSize(&v1alpha1.PrivateKeySpec{Algorithm: v1alpha1.KeyAlgorithmECDSA, Size: 2048}); err == nil {
		t.Error("ECDSA with size 2048 should be rejected")
	}
	if _, _, err := keyAlgorithmAndSize(&v1alpha1.PrivateKeySpec{Algorithm: v1alpha1.KeyAlgorithmRSA, Size: 256}); err == nil {
		t.Error("RSA with size 256 should be rejected")
	}
}

func TestValidate(t *testing.T) {
	manyNames := make([]string, 26)
	for i := range manyNames {
		manyNames[i] = "host" + string(rune('a'+i)) + ".example.com"
	}

	tests := []struct {
		name    string
		dc      *v1alpha1.DomainCertificate
		issuer  *certmanager.ClusterIssuer
		wantNil bool
		want    string
	}{
		{"private client certificate is fine", withUsage(v1alpha1.IssuerPrivate, v1alpha1.UsageClientAuth, "db.internal"), caIssuer(), true, ""},
		{"acme rejects client auth", withUsage(v1alpha1.IssuerACME, v1alpha1.UsageClientAuth, "example.com"), acmeIssuerWith("", true), false, v1alpha1.ReasonClientCertNeedsPrivateCA},
		{"acme wildcard without dns01", domainCertificateWith(v1alpha1.IssuerACME, "*.example.com"), acmeIssuerWith("", false), false, v1alpha1.ReasonWildcardNeedsDNS01},
		{"acme wildcard with dns01", domainCertificateWith(v1alpha1.IssuerACME, "*.example.com"), acmeIssuerWith("", true), true, ""},
		{"acme plain name without dns01", domainCertificateWith(v1alpha1.IssuerACME, "example.com"), acmeIssuerWith("", false), true, ""},
		{"classic profile allows many names", domainCertificateWith(v1alpha1.IssuerACME, manyNames...), acmeIssuerWith("", true), true, ""},
		{"tlsserver profile limits names", domainCertificateWith(v1alpha1.IssuerACME, manyNames...), acmeIssuerWith("tlsserver", true), false, v1alpha1.ReasonTooManyNamesForProfile},
		{"shortlived profile limits names", domainCertificateWith(v1alpha1.IssuerACME, manyNames...), acmeIssuerWith("shortlived", true), false, v1alpha1.ReasonTooManyNamesForProfile},
		{"bad key size", withKey(v1alpha1.IssuerPrivate, &v1alpha1.PrivateKeySpec{Algorithm: v1alpha1.KeyAlgorithmECDSA, Size: 4096}, "db.internal"), caIssuer(), false, v1alpha1.ReasonInvalidKeySpec},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validate(tt.dc, tt.issuer)
			if tt.wantNil {
				if err != nil {
					t.Fatalf("validate() = %v, want nil", err)
				}
				return
			}
			if err == nil || err.Reason != tt.want {
				t.Fatalf("validate() = %v, want reason %s", err, tt.want)
			}
		})
	}
}

func withUsage(issuer v1alpha1.IssuerKind, usage v1alpha1.KeyUsage, names ...string) *v1alpha1.DomainCertificate {
	dc := domainCertificateWith(issuer, names...)
	dc.Spec.Usages = []v1alpha1.KeyUsage{usage}
	return dc
}

func withKey(issuer v1alpha1.IssuerKind, key *v1alpha1.PrivateKeySpec, names ...string) *v1alpha1.DomainCertificate {
	dc := domainCertificateWith(issuer, names...)
	dc.Spec.PrivateKey = key
	return dc
}

func TestSpecSatisfiedIgnoresCertManagerDefaults(t *testing.T) {
	dc := domainCertificateWith(v1alpha1.IssuerPrivate, "example.com")
	dc.Spec.Duration = &metav1.Duration{Duration: 2160 * time.Hour}
	desired := desiredCertificateSpec(dc, "wecert-private-ca")

	// What the cluster holds after cert-manager's webhook filled in its defaults:
	// no explicit algorithm or size, the default usages, the same duration spelled differently.
	current := desired
	current.PrivateKey = &certmanager.PrivateKey{RotationPolicy: "Always"}
	current.Usages = []string{"digital signature", "key encipherment", "server auth"}
	current.Duration = "2160h"

	if !specSatisfied(current, desired) {
		t.Error("a Certificate with cert-manager's defaults should be left alone")
	}
}

func TestSpecSatisfiedDetectsChanges(t *testing.T) {
	dc := domainCertificateWith(v1alpha1.IssuerPrivate, "example.com")
	desired := desiredCertificateSpec(dc, "wecert-private-ca")

	changed := desired
	changed.DNSNames = []string{"www.example.com"}
	if specSatisfied(changed, desired) {
		t.Error("different dnsNames should not be satisfied")
	}

	changed = desired
	changed.IssuerRef.Name = "other-issuer"
	if specSatisfied(changed, desired) {
		t.Error("a different issuer should not be satisfied")
	}

	changed = desired
	changed.PrivateKey = &certmanager.PrivateKey{Algorithm: "ECDSA", Size: 384, RotationPolicy: "Always"}
	if specSatisfied(changed, desired) {
		t.Error("a different key size should not be satisfied")
	}

	changed = desired
	changed.Usages = []string{"client auth"}
	if specSatisfied(changed, desired) {
		t.Error("different usages should not be satisfied")
	}
}
