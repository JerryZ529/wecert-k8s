// Package v1alpha1 contains the API Schema for the wecert.io v1alpha1 API group.
// +kubebuilder:object:generate=true
// +groupName=wecert.io
package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

var (
	// GroupVersion is the group version of the DomainCertificate API.
	GroupVersion = schema.GroupVersion{Group: "wecert.io", Version: "v1alpha1"}

	// SchemeBuilder adds this group's types to a scheme.
	SchemeBuilder = runtime.NewSchemeBuilder(addKnownTypes)

	// AddToScheme adds this group's types to a scheme.
	AddToScheme = SchemeBuilder.AddToScheme
)

// addKnownTypes registers the DomainCertificate types with a scheme.
func addKnownTypes(s *runtime.Scheme) error {
	s.AddKnownTypes(GroupVersion, &DomainCertificate{}, &DomainCertificateList{})
	metav1.AddToGroupVersion(s, GroupVersion)
	return nil
}
