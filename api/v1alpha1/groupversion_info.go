// Package v1alpha1 contains the API Schema for the wecert.io v1alpha1 API group.
// +kubebuilder:object:generate=true
// +groupName=wecert.io
package v1alpha1

import (
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/scheme"
)

var (
	// GroupVersion is the group version of the DomainCertificate API.
	GroupVersion = schema.GroupVersion{Group: "wecert.io", Version: "v1alpha1"}

	// SchemeBuilder registers the DomainCertificate types with a runtime scheme.
	SchemeBuilder = &scheme.Builder{GroupVersion: GroupVersion}

	// AddToScheme adds this group's types to a scheme.
	AddToScheme = SchemeBuilder.AddToScheme
)
