package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// IssuerKind selects where a certificate comes from.
//
// private signs the certificate with the cluster's private CA. It is the only
// choice for internal names, for client certificates, and for mTLS.
//
// acme requests the certificate from the public ACME issuer (Let's Encrypt).
// The domain must be publicly reachable through the configured DNS-01 solver.
//
// +kubebuilder:validation:Enum=private;acme
type IssuerKind string

const (
	// IssuerPrivate signs the certificate with the cluster's private CA.
	IssuerPrivate IssuerKind = "private"
	// IssuerACME requests the certificate from the public ACME issuer.
	IssuerACME IssuerKind = "acme"
)

// KeyUsage is an X.509 key usage, spelled the way cert-manager spells it.
//
// +kubebuilder:validation:Enum="digital signature";"key encipherment";"server auth";"client auth"
type KeyUsage string

const (
	UsageDigitalSignature KeyUsage = "digital signature"
	UsageKeyEncipherment  KeyUsage = "key encipherment"
	UsageServerAuth       KeyUsage = "server auth"
	UsageClientAuth       KeyUsage = "client auth"
)

// KeyAlgorithm is the private key algorithm.
// +kubebuilder:validation:Enum=ECDSA;RSA
type KeyAlgorithm string

const (
	KeyAlgorithmECDSA KeyAlgorithm = "ECDSA"
	KeyAlgorithmRSA   KeyAlgorithm = "RSA"
)

// Condition types reported on a DomainCertificate.
const (
	// ConditionReady is True when the certificate has been issued and stored in
	// its Secret, and False while it is being issued or when something is wrong.
	ConditionReady = "Ready"
)

// Reasons reported on the Ready condition.
const (
	// ReasonReady: the certificate is issued and stored in the Secret.
	ReasonReady = "Ready"
	// ReasonIssuing: the certificate has been requested and is not issued yet.
	ReasonIssuing = "Issuing"
	// ReasonCertificateNotReady: cert-manager reports the certificate as not ready.
	ReasonCertificateNotReady = "CertificateNotReady"
	// ReasonIssuerNotReady: the ClusterIssuer for spec.issuer is missing or not Ready.
	ReasonIssuerNotReady = "IssuerNotReady"
	// ReasonIssuerMismatch: the ClusterIssuer is not of the type spec.issuer requires.
	ReasonIssuerMismatch = "IssuerMismatch"
	// ReasonWildcardNeedsDNS01: a wildcard name needs a DNS-01 solver on the ACME issuer.
	ReasonWildcardNeedsDNS01 = "WildcardNeedsDNS01"
	// ReasonClientCertNeedsPrivateCA: a client certificate cannot come from the ACME issuer.
	ReasonClientCertNeedsPrivateCA = "ClientCertNeedsPrivateCA"
	// ReasonTooManyNamesForProfile: the ACME profile limits the certificate to 25 names.
	ReasonTooManyNamesForProfile = "TooManyNamesForProfile"
	// ReasonInvalidKeySpec: the private key algorithm and size do not go together.
	ReasonInvalidKeySpec = "InvalidKeySpec"
	// ReasonCertificateConflict: a Certificate with this name exists that this DomainCertificate does not own.
	ReasonCertificateConflict = "CertificateConflict"
	// ReasonReconcileError: the reconciliation failed with an error, for example a refused update.
	ReasonReconcileError = "ReconcileError"
)

// PrivateKeySpec describes the private key of the certificate.
type PrivateKeySpec struct {
	// Algorithm of the private key. Default: ECDSA.
	Algorithm KeyAlgorithm `json:"algorithm,omitempty"`

	// Size of the private key in bits. 256 or 384 for ECDSA, 2048, 3072 or 4096 for RSA.
	// Default: 256 for ECDSA and 2048 for RSA.
	// +kubebuilder:validation:Enum=0;256;384;2048;3072;4096
	Size int `json:"size,omitempty"`
}

// DomainCertificateSpec describes a certificate for a set of DNS names.
//
// A DomainCertificate is turned into a cert-manager Certificate, so cert-manager
// issues and renews the certificate and stores it in a kubernetes.io/tls Secret.
//
// +kubebuilder:validation:XValidation:rule="self.dnsNames.all(n, n.matches('^[a-z0-9.-]+$'))",message="dnsNames must be lowercase DNS names, for example www.example.com or *.example.com"
// +kubebuilder:validation:XValidation:rule="self.dnsNames.all(n, !n.contains('*') || (n.startsWith('*.') && !n.substring(2).contains('*')))",message="a wildcard is only allowed as the leftmost label, for example *.example.com"
// +kubebuilder:validation:XValidation:rule="!(self.issuer == 'acme' && has(self.usages) && 'client auth' in self.usages)",message="usages 'client auth' is only valid with issuer private. The ACME issuer no longer issues client certificates"
// +kubebuilder:validation:XValidation:rule="!(self.issuer == 'acme' && has(self.duration))",message="duration is only valid with issuer private. The ACME CA decides the certificate lifetime"
// +kubebuilder:validation:XValidation:rule="!(self.issuer == 'acme' && has(self.renewBefore))",message="renewBefore is only valid with issuer private. The ACME CA decides the certificate lifetime"
type DomainCertificateSpec struct {
	// DNSNames are the names the certificate is valid for. A wildcard is only
	// allowed as the leftmost label, for example "*.example.com". With issuer
	// acme a wildcard needs a DNS-01 solver on the ACME issuer.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=100
	// +kubebuilder:validation:items:MinLength=1
	// +kubebuilder:validation:items:MaxLength=253
	DNSNames []string `json:"dnsNames"`

	// Issuer selects where the certificate comes from: private or acme.
	// +kubebuilder:validation:Required
	Issuer IssuerKind `json:"issuer"`

	// SecretName is the kubernetes.io/tls Secret the certificate is stored in.
	// Default: "<name>-tls".
	// +kubebuilder:validation:Optional
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?([.][a-z0-9]([-a-z0-9]*[a-z0-9])?)*$`
	SecretName string `json:"secretName,omitempty"`

	// CommonName of the certificate. Optional: the names in dnsNames are what
	// TLS clients check. At most 64 characters.
	// +kubebuilder:validation:Optional
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=64
	CommonName string `json:"commonName,omitempty"`

	// Duration is the requested lifetime of the certificate. Only valid with
	// issuer private, for example "2160h". With issuer acme the CA decides.
	// +kubebuilder:validation:Optional
	Duration *metav1.Duration `json:"duration,omitempty"`

	// RenewBefore is how long before expiry the certificate is renewed. Only
	// valid with issuer private, for example "720h". With issuer acme the
	// certificate is renewed two thirds of the way through its lifetime.
	// +kubebuilder:validation:Optional
	RenewBefore *metav1.Duration `json:"renewBefore,omitempty"`

	// Usages of the certificate. Optional. When omitted cert-manager chooses
	// the usages for a TLS server certificate. Set ["client auth"] for a
	// client certificate. "client auth" is only valid with issuer private.
	// +kubebuilder:validation:Optional
	// +kubebuilder:validation:MaxItems=4
	Usages []KeyUsage `json:"usages,omitempty"`

	// PrivateKey of the certificate. Optional.
	// +kubebuilder:validation:Optional
	PrivateKey *PrivateKeySpec `json:"privateKey,omitempty"`
}

// IssuerRef names the ClusterIssuer that issues the certificate.
type IssuerRef struct {
	Group string `json:"group"`
	Kind  string `json:"kind"`
	Name  string `json:"name"`
}

// DomainCertificateStatus reports the state of the certificate.
type DomainCertificateStatus struct {
	// Conditions of the DomainCertificate. The Ready condition is True when the
	// certificate is issued and stored in its Secret.
	// +optional
	// +listType=atomic
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// SecretName is the Secret the certificate is stored in.
	// +optional
	SecretName string `json:"secretName,omitempty"`

	// IssuerRef is the ClusterIssuer that issues the certificate.
	// +optional
	IssuerRef *IssuerRef `json:"issuerRef,omitempty"`

	// NotAfter is the expiry time of the issued certificate.
	// +optional
	// +kubebuilder:validation:Type=string
	// +kubebuilder:validation:Format=date-time
	NotAfter *metav1.Time `json:"notAfter,omitempty"`

	// RenewalTime is when cert-manager plans to renew the certificate.
	// +optional
	// +kubebuilder:validation:Type=string
	// +kubebuilder:validation:Format=date-time
	RenewalTime *metav1.Time `json:"renewalTime,omitempty"`

	// LastFailureTime is when the last issuance or renewal failed.
	// +optional
	// +kubebuilder:validation:Type=string
	// +kubebuilder:validation:Format=date-time
	LastFailureTime *metav1.Time `json:"lastFailureTime,omitempty"`

	// ObservedGeneration is the generation of the spec this status describes.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
}

//+kubebuilder:object:root=true
//+kubebuilder:subresource:status
//+kubebuilder:resource:scope=Namespaced,shortName=dcert
//+kubebuilder:printcolumn:name="Ready",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].status`
//+kubebuilder:printcolumn:name="Secret",type=string,JSONPath=`.status.secretName`
//+kubebuilder:printcolumn:name="Issuer",type=string,JSONPath=`.spec.issuer`
//+kubebuilder:printcolumn:name="Not After",type=string,JSONPath=`.status.notAfter`
//+kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`

// DomainCertificate requests a certificate for a set of DNS names and stores
// it in a kubernetes.io/tls Secret.
//
// The certificate is issued and renewed by cert-manager. A DomainCertificate
// is translated into a cert-manager Certificate in the same namespace; delete
// the DomainCertificate and both the Certificate and its Secret are deleted.
type DomainCertificate struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec DomainCertificateSpec `json:"spec,omitempty"`
	// +optional
	Status DomainCertificateStatus `json:"status,omitempty"`
}

//+kubebuilder:object:root=true

// DomainCertificateList contains a list of DomainCertificate.
type DomainCertificateList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []DomainCertificate `json:"items"`
}
