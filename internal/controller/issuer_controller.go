package controller

import (
	"context"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/predicate"

	"github.com/JerryZ529/wecert-k8s/api/v1alpha1"
	"github.com/JerryZ529/wecert-k8s/internal/controller/certmanager"
	"github.com/JerryZ529/wecert-k8s/internal/metrics"
)

// IssuerReconciler keeps wecert_k8s_issuer_ready current for the two
// ClusterIssuers the chart creates. Without it, an issuer that no
// DomainCertificate uses would never be reported.
type IssuerReconciler struct {
	client.Client
	PrivateIssuerName string
	ACMEIssuerName    string
}

// Reconcile publishes whether one of the two issuers is Ready.
func (r *IssuerReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	kind := issuerMetricKind(r, req.Name)
	issuer, err := certmanager.GetClusterIssuer(ctx, r.Client, req.Name)
	switch {
	case apierrors.IsNotFound(err):
		metrics.PublishIssuer(req.Name, kind, false)
	case err != nil:
		return ctrl.Result{}, err
	default:
		metrics.PublishIssuer(req.Name, kind, issuer.ReadyCondition().IsTrue())
	}
	return ctrl.Result{}, nil
}

// SetupWithManager watches only the two ClusterIssuers the chart creates.
func (r *IssuerReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		Named("issuer").
		For(certmanager.NewClusterIssuer()).
		WithEventFilter(predicate.NewPredicateFuncs(func(object client.Object) bool {
			return object.GetName() == r.PrivateIssuerName || object.GetName() == r.ACMEIssuerName
		})).
		Complete(r)
}

// issuerMetricKind names the kind of an issuer by the name it was given.
func issuerMetricKind(r *IssuerReconciler, name string) string {
	if name == r.ACMEIssuerName {
		return string(v1alpha1.IssuerACME)
	}
	return string(v1alpha1.IssuerPrivate)
}
