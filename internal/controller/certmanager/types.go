// Package certmanager gives typed access to the cert-manager resources
// wecert-k8s reads and writes.
//
// The real API types live in github.com/cert-manager/cert-manager, whose Go
// module requires a newer Go than this project builds with. This package goes
// through unstructured objects instead and mirrors only the fields we use, so
// that module stays out of the build.
package certmanager

import (
	"context"
	"fmt"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// API group and version of the cert-manager resources wecert-k8s uses.
const (
	GroupName  = "cert-manager.io"
	APIVersion = "cert-manager.io/v1"

	// KindCertificate and KindClusterIssuer are the kinds wecert-k8s works with.
	KindCertificate   = "Certificate"
	KindClusterIssuer = "ClusterIssuer"
)

// GroupKinds of the resources wecert-k8s works with.
var (
	CertificateGK   = schema.GroupKind{Group: GroupName, Kind: KindCertificate}
	ClusterIssuerGK = schema.GroupKind{Group: GroupName, Kind: KindClusterIssuer}
)

// ConditionTypeReady is cert-manager's Ready condition.
const ConditionTypeReady = "Ready"

// NewCertificate returns an empty unstructured Certificate.
func NewCertificate() *unstructured.Unstructured {
	u := &unstructured.Unstructured{Object: map[string]any{}}
	u.SetGroupVersionKind(CertificateGK.WithVersion("v1"))
	return u
}

// NewClusterIssuer returns an empty unstructured ClusterIssuer.
func NewClusterIssuer() *unstructured.Unstructured {
	u := &unstructured.Unstructured{Object: map[string]any{}}
	u.SetGroupVersionKind(ClusterIssuerGK.WithVersion("v1"))
	return u
}

// Condition mirrors the fields of a cert-manager condition that wecert-k8s reads.
type Condition struct {
	Type               string `json:"type"`
	Status             string `json:"status"`
	Reason             string `json:"reason,omitempty"`
	Message            string `json:"message,omitempty"`
	ObservedGeneration int64  `json:"observedGeneration,omitempty"`
	LastTransitionTime string `json:"lastTransitionTime,omitempty"`
}

// IsTrue reports whether the condition has status True.
func (c *Condition) IsTrue() bool { return c != nil && c.Status == string(metav1.ConditionTrue) }

// CAIssuer mirrors spec.ca of a ClusterIssuer.
type CAIssuer struct {
	SecretName string `json:"secretName"`
}

// ACMEIssuer mirrors the fields of spec.acme that wecert-k8s reads.
type ACMEIssuer struct {
	Server  string            `json:"server"`
	Email   string            `json:"email,omitempty"`
	Profile string            `json:"profile,omitempty"`
	Solvers []ChallengeSolver `json:"solvers,omitempty"`
}

// HasDNS01 reports whether at least one solver uses DNS-01.
func (a *ACMEIssuer) HasDNS01() bool {
	if a == nil {
		return false
	}
	for i := range a.Solvers {
		if a.Solvers[i].DNS01 != nil {
			return true
		}
	}
	return false
}

// ChallengeSolver mirrors one entry of spec.acme.solvers.
type ChallengeSolver struct {
	DNS01  map[string]any `json:"dns01,omitempty"`
	HTTP01 map[string]any `json:"http01,omitempty"`
}

// ClusterIssuer mirrors the fields of a cert-manager ClusterIssuer that
// wecert-k8s reads.
type ClusterIssuer struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              struct {
		SelfSigned map[string]any `json:"selfSigned,omitempty"`
		CA         *CAIssuer      `json:"ca,omitempty"`
		ACME       *ACMEIssuer    `json:"acme,omitempty"`
	} `json:"spec"`
	Status struct {
		Conditions []Condition `json:"conditions,omitempty"`
	} `json:"status,omitempty"`
}

// IsCA reports whether the issuer is a CA issuer.
func (ci *ClusterIssuer) IsCA() bool { return ci.Spec.CA != nil }

// IsACME reports whether the issuer is an ACME issuer.
func (ci *ClusterIssuer) IsACME() bool { return ci.Spec.ACME != nil }

// ReadyCondition returns the Ready condition, or nil when it is not set.
func (ci *ClusterIssuer) ReadyCondition() *Condition {
	return condition(ci.Status.Conditions, ConditionTypeReady)
}

// GetClusterIssuer reads the ClusterIssuer called name.
func GetClusterIssuer(ctx context.Context, r client.Reader, name string) (*ClusterIssuer, error) {
	u := NewClusterIssuer()
	if err := r.Get(ctx, client.ObjectKey{Name: name}, u); err != nil {
		return nil, err
	}
	var ci ClusterIssuer
	if err := convert(u, &ci); err != nil {
		return nil, fmt.Errorf("parse ClusterIssuer %s: %w", name, err)
	}
	return &ci, nil
}

// IssuerReference mirrors cert-manager's issuerRef: the issuer a Certificate asks for a certificate from.
type IssuerReference struct {
	Group string `json:"group"`
	Name  string `json:"name"`
	Kind  string `json:"kind"`
}

// CertificateSpec mirrors the fields of a cert-manager Certificate spec that
// wecert-k8s manages. Fields wecert-k8s leaves to cert-manager are not here,
// so they are never compared and never overwritten on purpose.
type CertificateSpec struct {
	SecretName  string          `json:"secretName"`
	CommonName  *string         `json:"commonName,omitempty"`
	DNSNames    []string        `json:"dnsNames"`
	Duration    string          `json:"duration,omitempty"`
	RenewBefore string          `json:"renewBefore,omitempty"`
	Usages      []string        `json:"usages,omitempty"`
	PrivateKey  *PrivateKey     `json:"privateKey,omitempty"`
	IssuerRef   IssuerReference `json:"issuerRef"`
	IsCA        bool            `json:"isCA,omitempty"`
}

// PrivateKey mirrors the fields of a cert-manager private key that wecert-k8s manages.
type PrivateKey struct {
	Algorithm      string `json:"algorithm,omitempty"`
	Size           int    `json:"size,omitempty"`
	RotationPolicy string `json:"rotationPolicy,omitempty"`
}

// certificateObject is the shape used to convert between unstructured and typed.
type certificateObject struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              CertificateSpec `json:"spec"`
}

// BuildCertificate returns the unstructured Certificate named name in namespace.
func BuildCertificate(namespace, name string, spec CertificateSpec, owners []metav1.OwnerReference) (*unstructured.Unstructured, error) {
	obj := certificateObject{
		TypeMeta:   metav1.TypeMeta{APIVersion: APIVersion, Kind: KindCertificate},
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace, OwnerReferences: owners},
		Spec:       spec,
	}
	m, err := runtime.DefaultUnstructuredConverter.ToUnstructured(&obj)
	if err != nil {
		return nil, fmt.Errorf("build Certificate %s/%s: %w", namespace, name, err)
	}
	return &unstructured.Unstructured{Object: m}, nil
}

// ParseCertificateSpec reads the fields of a Certificate that wecert-k8s manages.
func ParseCertificateSpec(u *unstructured.Unstructured) (CertificateSpec, error) {
	var obj certificateObject
	if err := convert(u, &obj); err != nil {
		return CertificateSpec{}, fmt.Errorf("parse Certificate %s: %w", u.GetName(), err)
	}
	return obj.Spec, nil
}

// SetCertificateSpec replaces the spec of a Certificate with the managed
// fields. Fields wecert-k8s does not manage are dropped and restored by
// cert-manager's defaulting webhook when the update is admitted.
func SetCertificateSpec(u *unstructured.Unstructured, spec CertificateSpec) error {
	m, err := runtime.DefaultUnstructuredConverter.ToUnstructured(&certificateObject{Spec: spec})
	if err != nil {
		return fmt.Errorf("serialise Certificate spec: %w", err)
	}
	u.Object["spec"] = m["spec"]
	return nil
}

// CertificateStatus mirrors the fields of a Certificate status that wecert-k8s reads.
type CertificateStatus struct {
	Conditions      []Condition `json:"conditions,omitempty"`
	NotBefore       string      `json:"notBefore,omitempty"`
	NotAfter        string      `json:"notAfter,omitempty"`
	RenewalTime     string      `json:"renewalTime,omitempty"`
	LastFailureTime string      `json:"lastFailureTime,omitempty"`
}

// ReadyCondition returns the Ready condition, or nil when it is not set.
func (s CertificateStatus) ReadyCondition() *Condition {
	return condition(s.Conditions, ConditionTypeReady)
}

// ParseCertificateStatus reads the status of a Certificate.
func ParseCertificateStatus(u *unstructured.Unstructured) (CertificateStatus, error) {
	var obj struct {
		Status CertificateStatus `json:"status"`
	}
	if err := convert(u, &obj); err != nil {
		return CertificateStatus{}, fmt.Errorf("parse Certificate status %s: %w", u.GetName(), err)
	}
	return obj.Status, nil
}

// GetCertificate reads the Certificate called name in namespace.
func GetCertificate(ctx context.Context, r client.Reader, namespace, name string) (*unstructured.Unstructured, error) {
	u := NewCertificate()
	if err := r.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, u); err != nil {
		return nil, err
	}
	return u, nil
}

func condition(conditions []Condition, condType string) *Condition {
	for i := range conditions {
		if conditions[i].Type == condType {
			return &conditions[i]
		}
	}
	return nil
}

// convert copies an unstructured object into a typed mirror. managedFields is
// dropped first: it is large, and nothing here reads it.
func convert(u *unstructured.Unstructured, into any) error {
	obj := u.DeepCopy()
	unstructured.RemoveNestedField(obj.Object, "metadata", "managedFields")
	return runtime.DefaultUnstructuredConverter.FromUnstructured(obj.Object, into)
}
