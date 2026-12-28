package controller

import (
	"fmt"
	"strings"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/JerryZ529/wecert-k8s/api/v1alpha1"
	"github.com/JerryZ529/wecert-k8s/internal/controller/certmanager"
)

const (
	defaultKeyAlgorithm = v1alpha1.KeyAlgorithmECDSA
	defaultECDSASize     = 256
	defaultRSASize       = 2048

	// rotationPolicyAlways rotates the private key on every renewal. It is also cert-manager's default.
	rotationPolicyAlways = "Always"

	// maxNamesLimitedProfile is the most names a Let's Encrypt certificate with
	// the tlsserver or shortlived profile may contain.
	maxNamesLimitedProfile = 25

	// acmeProfileTLSServer and acmeProfileShortLived are the Let's Encrypt profiles with a name limit.
	acmeProfileTLSServer  = "tlsserver"
	acmeProfileShortLived = "shortlived"
)

// defaultServerUsages is what cert-manager chooses for a TLS server
// certificate when spec.usages is left empty.
var defaultServerUsages = []string{"digital signature", "key encipherment", "server auth"}

// validationError says why a DomainCertificate cannot be issued as it stands.
// Reason is reported on the Ready condition.
type validationError struct {
	Reason  string
	Message string
}

func (e *validationError) Error() string { return e.Message }

// issuerName returns the name of the ClusterIssuer that issues certificates of this kind.
func (r *DomainCertificateReconciler) issuerName(kind v1alpha1.IssuerKind) string {
	if kind == v1alpha1.IssuerACME {
		return r.ACMEIssuerName
	}
	return r.PrivateIssuerName
}

// secretName returns the Secret the certificate is stored in.
func secretName(dc *v1alpha1.DomainCertificate) string {
	if dc.Spec.SecretName != "" {
		return dc.Spec.SecretName
	}
	return dc.Name + "-tls"
}

// keyAlgorithmAndSize resolves the private key algorithm and size, applying defaults.
func keyAlgorithmAndSize(pk *v1alpha1.PrivateKeySpec) (v1alpha1.KeyAlgorithm, int, *validationError) {
	algorithm := defaultKeyAlgorithm
	var size int
	if pk != nil {
		if pk.Algorithm != "" {
			algorithm = pk.Algorithm
		}
		size = pk.Size
	}
	switch algorithm {
	case v1alpha1.KeyAlgorithmECDSA:
		if size == 0 {
			size = defaultECDSASize
		}
		if size != 256 && size != 384 {
			return "", 0, &validationError{Reason: v1alpha1.ReasonInvalidKeySpec,
				Message: fmt.Sprintf("privateKey.size %d is not valid for ECDSA: use 256 or 384", size)}
		}
	case v1alpha1.KeyAlgorithmRSA:
		if size == 0 {
			size = defaultRSASize
		}
		if size != 2048 && size != 3072 && size != 4096 {
			return "", 0, &validationError{Reason: v1alpha1.ReasonInvalidKeySpec,
				Message: fmt.Sprintf("privateKey.size %d is not valid for RSA: use 2048, 3072 or 4096", size)}
		}
	default:
		return "", 0, &validationError{Reason: v1alpha1.ReasonInvalidKeySpec,
			Message: fmt.Sprintf("privateKey.algorithm %q is not supported: use ECDSA or RSA", algorithm)}
	}
	return algorithm, size, nil
}

// validate checks a DomainCertificate against the issuer it selects. It returns
// nil when the certificate can be requested.
func validate(dc *v1alpha1.DomainCertificate, issuer *certmanager.ClusterIssuer) *validationError {
	if _, _, err := keyAlgorithmAndSize(dc.Spec.PrivateKey); err != nil {
		return err
	}
	if dc.Spec.Issuer != v1alpha1.IssuerACME {
		return nil
	}
	for _, usage := range dc.Spec.Usages {
		if usage == v1alpha1.UsageClientAuth {
			return &validationError{Reason: v1alpha1.ReasonClientCertNeedsPrivateCA,
				Message: "usages contains 'client auth', but the ACME issuer no longer issues client certificates: use issuer private"}
		}
	}
	if hasWildcard(dc.Spec.DNSNames) && !issuer.Spec.ACME.HasDNS01() {
		return &validationError{Reason: v1alpha1.ReasonWildcardNeedsDNS01,
			Message: "dnsNames contains a wildcard, so the ACME issuer needs a DNS-01 solver: configure acme.solvers in the wecert-k8s chart"}
	}
	profile := issuer.Spec.ACME.Profile
	if profile == acmeProfileTLSServer || profile == acmeProfileShortLived {
		if len(dc.Spec.DNSNames) > maxNamesLimitedProfile {
			return &validationError{Reason: v1alpha1.ReasonTooManyNamesForProfile,
				Message: fmt.Sprintf("dnsNames has %d names, but the ACME profile %s allows at most %d", len(dc.Spec.DNSNames), profile, maxNamesLimitedProfile)}
		}
	}
	return nil
}

// desiredCertificateSpec returns the cert-manager Certificate spec a DomainCertificate stands for.
func desiredCertificateSpec(dc *v1alpha1.DomainCertificate, issuerName string) certmanager.CertificateSpec {
	algorithm, size, err := keyAlgorithmAndSize(dc.Spec.PrivateKey)
	if err != nil {
		// validate has already rejected this combination.
		algorithm, size = defaultKeyAlgorithm, defaultECDSASize
	}
	spec := certmanager.CertificateSpec{
		SecretName: secretName(dc),
		DNSNames:   append([]string(nil), dc.Spec.DNSNames...),
		PrivateKey: &certmanager.PrivateKey{
			Algorithm:      string(algorithm),
			Size:           size,
			RotationPolicy: rotationPolicyAlways,
		},
		IssuerRef: certmanager.IssuerReference{Group: certmanager.GroupName, Kind: certmanager.KindClusterIssuer, Name: issuerName},
	}
	if name := dc.Spec.CommonName; name != "" {
		spec.CommonName = &name
	}
	for _, usage := range dc.Spec.Usages {
		spec.Usages = append(spec.Usages, string(usage))
	}
	// With the ACME issuer the CA decides the lifetime, and cert-manager renews
	// two thirds of the way through it, so no duration is sent.
	if dc.Spec.Issuer == v1alpha1.IssuerPrivate {
		spec.Duration = durationString(dc.Spec.Duration)
		spec.RenewBefore = durationString(dc.Spec.RenewBefore)
	}
	return spec
}

func durationString(d *metav1.Duration) string {
	if d == nil {
		return ""
	}
	return d.Duration().String()
}

func hasWildcard(names []string) bool {
	for _, name := range names {
		if strings.HasPrefix(name, "*.") {
			return true
		}
	}
	return false
}

// specSatisfied reports whether current, the spec on the cluster, already
// expresses desired. cert-manager's defaulting webhook fills in defaults on
// create, so both sides are normalised before they are compared.
func specSatisfied(current, desired certmanager.CertificateSpec) bool {
	if current.SecretName != desired.SecretName || current.IssuerRef != desired.IssuerRef || current.IsCA != desired.IsCA {
		return false
	}
	if !equalStrings(current.DNSNames, desired.DNSNames) {
		return false
	}
	if !equalDuration(current.Duration, desired.Duration) || !equalDuration(current.RenewBefore, desired.RenewBefore) {
		return false
	}
	if stringValue(current.CommonName) != stringValue(desired.CommonName) {
		return false
	}
	if !equalStringSets(normalizeUsages(current.Usages), normalizeUsages(desired.Usages)) {
		return false
	}
	return equalPrivateKeys(current.PrivateKey, desired.PrivateKey)
}

// normalizeUsages returns the usages in effect: cert-manager's server
// certificate default when the field is empty.
func normalizeUsages(usages []string) []string {
	if len(usages) == 0 {
		return defaultServerUsages
	}
	return usages
}

// equalPrivateKeys compares algorithm and size, and the rotation policy when
// the one on the cluster is set.
func equalPrivateKeys(current, desired *certmanager.PrivateKey) bool {
	curAlgorithm, curSize, curRotation := normalizePrivateKey(current)
	desAlgorithm, desSize, desRotation := normalizePrivateKey(desired)
	if curAlgorithm != desAlgorithm || curSize != desSize {
		return false
	}
	return curRotation == "" || curRotation == desRotation
}

// normalizePrivateKey applies the same defaults cert-manager applies.
func normalizePrivateKey(key *certmanager.PrivateKey) (algorithm string, size int, rotation string) {
	if key != nil {
		algorithm, size, rotation = key.Algorithm, key.Size, key.RotationPolicy
	}
	if algorithm == "" {
		algorithm = string(defaultKeyAlgorithm)
	}
	if size == 0 {
		if algorithm == string(v1alpha1.KeyAlgorithmRSA) {
			size = defaultRSASize
		} else {
			size = defaultECDSASize
		}
	}
	return algorithm, size, rotation
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func equalStringSets(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	counts := make(map[string]int, len(a))
	for _, s := range a {
		counts[s]++
	}
	for _, s := range b {
		counts[s]--
		if counts[s] < 0 {
			return false
		}
	}
	return true
}

// equalDuration compares two Go duration strings by the duration they denote,
// so "2160h" and "2160h0m0s" are the same.
func equalDuration(a, b string) bool {
	return parseDuration(a) == parseDuration(b)
}

func parseDuration(s string) time.Duration {
	if s == "" {
		return 0
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return -1
	}
	return d
}

func stringValue(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
