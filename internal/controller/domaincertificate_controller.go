// Package controller contains the DomainCertificate controller.
package controller

import (
	"context"
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/events"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/JerryZ529/wecert-k8s/api/v1alpha1"
	"github.com/JerryZ529/wecert-k8s/internal/controller/certmanager"
	"github.com/JerryZ529/wecert-k8s/internal/metrics"
)

// finalizerName marks a DomainCertificate whose Certificate and Secret the
// controller still has to remove.
const finalizerName = "wecert.io/cleanup"

// certificateNameAnnotation is how cert-manager marks the Secret it wrote for a Certificate.
const certificateNameAnnotation = "cert-manager.io/certificate-name"

// issuerNotReadyRequeue is how long to wait before looking again at an issuer
// that does not exist yet or is not Ready yet.
const issuerNotReadyRequeue = 30 * time.Second

// DomainCertificateReconciler turns each DomainCertificate into a cert-manager
// Certificate and reports the result on its status.
//
// The permissions this needs:
//
// +kubebuilder:rbac:groups=wecert.io,resources=domaincertificates,verbs=get;list;watch;update;patch
// +kubebuilder:rbac:groups=wecert.io,resources=domaincertificates/status,verbs=get;patch;update
// +kubebuilder:rbac:groups=cert-manager.io,resources=certificates,verbs=create;delete;get;list;patch;update;watch
// +kubebuilder:rbac:groups=cert-manager.io,resources=clusterissuers,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=secrets,verbs=get;delete
// +kubebuilder:rbac:groups="",resources=events,verbs=create;patch
type DomainCertificateReconciler struct {
	client.Client
	Scheme *runtime.Scheme

	// PrivateIssuerName is the ClusterIssuer behind issuer: private.
	PrivateIssuerName string
	// ACMEIssuerName is the ClusterIssuer behind issuer: acme.
	ACMEIssuerName string
	// Secrets reads and deletes Secrets without the manager's cache, so that
	// the controller needs no permission to list them.
	Secrets client.Client
	// Recorder emits events on the DomainCertificate.
	Recorder events.EventRecorder
}

// Reconcile converges the Certificate of one DomainCertificate and mirrors
// the cert-manager status back onto it.
func (r *DomainCertificateReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	log := logf.FromContext(ctx)

	var dc v1alpha1.DomainCertificate
	if err := r.Get(ctx, req.NamespacedName, &dc); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if !dc.DeletionTimestamp.IsZero() {
		return r.finalize(ctx, &dc)
	}

	// 1. The issuer this DomainCertificate selects.
	issuerName := r.issuerName(dc.Spec.Issuer)
	issuer, err := certmanager.GetClusterIssuer(ctx, r.Client, issuerName)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return r.notReady(ctx, &dc, v1alpha1.ReasonIssuerNotReady,
				fmt.Sprintf("ClusterIssuer %s does not exist. Install the wecert-k8s chart to create it.", issuerName), issuerNotReadyRequeue)
		}
		return r.fail(ctx, &dc, err)
	}

	// 2. The issuer must be of the kind this DomainCertificate needs.
	if !issuerMatches(dc.Spec.Issuer, issuer) {
		return r.refuse(ctx, &dc, v1alpha1.ReasonIssuerMismatch,
			fmt.Sprintf("ClusterIssuer %s is a %s issuer, but issuer %q needs a %s issuer. Check the issuerName settings of the wecert-k8s chart.",
				issuerName, issuerKind(issuer), dc.Spec.Issuer, requiredIssuerKind(dc.Spec.Issuer)))
	}

	// 3. An issuer that is not Ready yet cannot issue anything.
	if !issuer.ReadyCondition().IsTrue() {
		return r.notReady(ctx, &dc, v1alpha1.ReasonIssuerNotReady,
			fmt.Sprintf("ClusterIssuer %s is not Ready yet (%s). Check it with: kubectl describe clusterissuer %s",
				issuerName, describeCondition(issuer.ReadyCondition()), issuerName), issuerNotReadyRequeue)
	}

	// 4. The request must be something this issuer can issue.
	if verr := validate(&dc, issuer); verr != nil {
		return r.refuse(ctx, &dc, verr.Reason, verr.Message)
	}

	// 5. The finalizer goes on before the Certificate is created, so a
	// DomainCertificate that is deleted takes its Secret with it: cert-manager
	// leaves the Secret in place when a Certificate is deleted.
	if controllerutil.AddFinalizer(&dc, finalizerName) {
		if err := r.Update(ctx, &dc); err != nil {
			if apierrors.IsNotFound(err) {
				return ctrl.Result{}, nil
			}
			return r.fail(ctx, &dc, fmt.Errorf("add the finalizer: %w", err))
		}
	}

	// 6. The cert-manager Certificate in the same namespace.
	desired := desiredCertificateSpec(&dc, issuerName)
	existing, err := certmanager.GetCertificate(ctx, r.Client, dc.Namespace, dc.Name)
	switch {
	case apierrors.IsNotFound(err):
		created, err := certmanager.BuildCertificate(dc.Namespace, dc.Name, desired, r.ownerReferences(&dc))
		if err != nil {
			return r.fail(ctx, &dc, err)
		}
		if err := r.Create(ctx, created); err != nil {
			if apierrors.IsAlreadyExists(err) {
				// Created in the meantime: look again shortly.
				return ctrl.Result{RequeueAfter: time.Second}, nil
			}
			return r.fail(ctx, &dc, fmt.Errorf("create Certificate %s/%s: %w", dc.Namespace, dc.Name, err))
		}
		log.Info("created Certificate", "certificate", dc.Name, "issuer", issuerName, "secret", desired.SecretName)
		existing = created
	case err != nil:
		return r.fail(ctx, &dc, err)
	default:
		if !metav1.IsControlledBy(existing, &dc) {
			return r.refuse(ctx, &dc, v1alpha1.ReasonCertificateConflict,
				fmt.Sprintf("Certificate %s/%s already exists and is not owned by this DomainCertificate. Rename one of them.", dc.Namespace, dc.Name))
		}
		current, err := certmanager.ParseCertificateSpec(existing)
		if err != nil {
			return r.fail(ctx, &dc, err)
		}
		if !specSatisfied(current, desired) {
			next := existing.DeepCopy()
			if err := certmanager.SetCertificateSpec(next, desired); err != nil {
				return r.fail(ctx, &dc, err)
			}
			if err := r.Update(ctx, next); err != nil {
				return r.fail(ctx, &dc, fmt.Errorf("update Certificate %s/%s: %w", dc.Namespace, dc.Name, err))
			}
			log.Info("updated Certificate", "certificate", dc.Name, "issuer", issuerName)
			existing = next
		}
	}

	// 7. Mirror what cert-manager reports.
	status, err := certmanager.ParseCertificateStatus(existing)
	if err != nil {
		return r.fail(ctx, &dc, err)
	}
	return r.mirrorStatus(ctx, &dc, status, desired.SecretName, issuerName)
}

// mirrorStatus copies the Ready condition and the times of the Certificate
// onto the DomainCertificate.
func (r *DomainCertificateReconciler) mirrorStatus(ctx context.Context, dc *v1alpha1.DomainCertificate, status certmanager.CertificateStatus, secret, issuerName string) (ctrl.Result, error) {
	var condition metav1.Condition
	ready := status.ReadyCondition()
	switch {
	case ready == nil:
		condition = newCondition(dc, metav1.ConditionFalse, v1alpha1.ReasonIssuing, "Waiting for cert-manager to issue the certificate")
	case ready.IsTrue():
		condition = newCondition(dc, metav1.ConditionTrue, v1alpha1.ReasonReady,
			fmt.Sprintf("Certificate is issued and stored in Secret %s", secret))
	case ready.Reason == v1alpha1.ReasonIssuing:
		condition = newCondition(dc, metav1.ConditionFalse, v1alpha1.ReasonIssuing,
			fmt.Sprintf("cert-manager is issuing the certificate%s", withDetail(ready)))
	default:
		condition = newCondition(dc, metav1.ConditionFalse, v1alpha1.ReasonCertificateNotReady,
			fmt.Sprintf("cert-manager reports that the certificate is not ready%s. Check it with: kubectl describe certificate %s -n %s",
				withDetail(ready), dc.Name, dc.Namespace))
	}
	err := r.writeStatus(ctx, dc, condition, issuerName, certificateTimes{
		notBefore:       parseTime(status.NotBefore),
		notAfter:        parseTime(status.NotAfter),
		renewalTime:     parseTime(status.RenewalTime),
		lastFailureTime: parseTime(status.LastFailureTime),
	})
	return ctrl.Result{}, err
}

// notReady records that the certificate cannot be issued right now and looks
// again after requeue.
func (r *DomainCertificateReconciler) notReady(ctx context.Context, dc *v1alpha1.DomainCertificate, reason, message string, requeue time.Duration) (ctrl.Result, error) {
	condition := newCondition(dc, metav1.ConditionFalse, reason, message)
	if err := r.writeStatus(ctx, dc, condition, r.issuerName(dc.Spec.Issuer), certificateTimes{}); err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{RequeueAfter: requeue}, nil
}

// refuse records a request that cannot be issued as it stands. It is not
// retried: the DomainCertificate or the issuer has to change first.
func (r *DomainCertificateReconciler) refuse(ctx context.Context, dc *v1alpha1.DomainCertificate, reason, message string) (ctrl.Result, error) {
	if r.Recorder != nil {
		r.Recorder.Eventf(dc, nil, corev1.EventTypeWarning, reason, "Refusing", "%s", message)
	}
	condition := newCondition(dc, metav1.ConditionFalse, reason, message)
	return ctrl.Result{}, r.writeStatus(ctx, dc, condition, r.issuerName(dc.Spec.Issuer), certificateTimes{})
}

// fail records a reconciliation error. The error is returned so that the
// request is retried with backoff.
func (r *DomainCertificateReconciler) fail(ctx context.Context, dc *v1alpha1.DomainCertificate, err error) (ctrl.Result, error) {
	logf.FromContext(ctx).Error(err, "reconcile failed", "domaincertificate", dc.Name, "namespace", dc.Namespace)
	// The original error decides the outcome; a status write that fails on top of it is only logged.
	condition := newCondition(dc, metav1.ConditionFalse, v1alpha1.ReasonReconcileError, err.Error())
	if statusErr := r.writeStatus(ctx, dc, condition, r.issuerName(dc.Spec.Issuer), certificateTimes{}); statusErr != nil {
		logf.FromContext(ctx).Error(statusErr, "could not write status", "domaincertificate", dc.Name)
	}
	return ctrl.Result{}, err
}

// certificateTimes are the times of the issued certificate that the status
// reports. A nil time is not reported.
type certificateTimes struct {
	notBefore, notAfter, renewalTime, lastFailureTime *metav1.Time
}

// writeStatus stores the Ready condition and the certificate times, and
// publishes the metrics of the DomainCertificate.
//
// Nothing is written when the status already says this, so a status write
// never triggers another pass. The metrics are published on every call,
// because they are kept in memory and do not survive a restart.
func (r *DomainCertificateReconciler) writeStatus(ctx context.Context, dc *v1alpha1.DomainCertificate, condition metav1.Condition, issuerName string, times certificateTimes) error {
	previous := meta.FindStatusCondition(dc.Status.Conditions, v1alpha1.ConditionReady)
	metrics.PublishDomainCertificate(metrics.Certificate{
		Namespace:   dc.Namespace,
		Name:        dc.Name,
		Issuer:      issuerName,
		Ready:       condition.Status == metav1.ConditionTrue,
		Reason:      condition.Reason,
		NotBefore:   timeOf(times.notBefore),
		NotAfter:    timeOf(times.notAfter),
		RenewalTime: timeOf(times.renewalTime),
	})

	next := dc.DeepCopy()
	meta.SetStatusCondition(&next.Status.Conditions, condition)
	next.Status.ObservedGeneration = dc.Generation
	next.Status.SecretName = secretName(dc)
	next.Status.IssuerRef = &v1alpha1.IssuerRef{Group: certmanager.GroupName, Kind: certmanager.KindClusterIssuer, Name: issuerName}
	next.Status.NotAfter = times.notAfter
	next.Status.RenewalTime = times.renewalTime
	next.Status.LastFailureTime = times.lastFailureTime
	if equality.Semantic.DeepEqual(next.Status, dc.Status) {
		return nil
	}
	if err := r.Status().Update(ctx, next); err != nil {
		if apierrors.IsConflict(err) {
			// The DomainCertificate changed meanwhile, for example because
			// its spec was edited. That change is reconciled on the event it
			// produced, so this stale write is simply dropped.
			return nil
		}
		return fmt.Errorf("update status of DomainCertificate %s: %w", dc.Name, err)
	}
	dc.Status = next.Status
	if conditionChanged(previous, condition) {
		logf.FromContext(ctx).Info("status changed", "domaincertificate", dc.Name, "namespace", dc.Namespace,
			"issuer", issuerName, "from", describeReadyCondition(previous),
			"to", fmt.Sprintf("%s/%s", condition.Status, condition.Reason), "message", condition.Message)
	}
	return nil
}

func conditionChanged(previous *metav1.Condition, next metav1.Condition) bool {
	return previous == nil || previous.Status != next.Status || previous.Reason != next.Reason
}

func describeReadyCondition(condition *metav1.Condition) string {
	if condition == nil {
		return "none"
	}
	return fmt.Sprintf("%s/%s", condition.Status, condition.Reason)
}

func timeOf(value *metav1.Time) time.Time {
	if value == nil {
		return time.Time{}
	}
	return value.Time
}

// finalize removes the Certificate and the Secret of a DomainCertificate that
// is being deleted, and then removes the finalizer. The Certificate goes
// because this object owns it. The Secret stays behind when cert-manager
// deletes a Certificate, so it is removed here, but only when cert-manager
// wrote it for this DomainCertificate.
func (r *DomainCertificateReconciler) finalize(ctx context.Context, dc *v1alpha1.DomainCertificate) (ctrl.Result, error) {
	metrics.RemoveDomainCertificate(dc.Namespace, dc.Name, r.issuerName(dc.Spec.Issuer))
	if !controllerutil.ContainsFinalizer(dc, finalizerName) {
		return ctrl.Result{}, nil
	}

	cert, err := certmanager.GetCertificate(ctx, r.Client, dc.Namespace, dc.Name)
	switch {
	case apierrors.IsNotFound(err):
	case err != nil:
		return r.fail(ctx, dc, err)
	case metav1.IsControlledBy(cert, dc):
		if err := r.Delete(ctx, cert); err != nil && !apierrors.IsNotFound(err) {
			return r.fail(ctx, dc, fmt.Errorf("delete Certificate %s/%s: %w", dc.Namespace, dc.Name, err))
		}
	}

	secret := &corev1.Secret{}
	// Secrets are read and deleted through the uncached client. The manager's
	// cached client would start watching every Secret in the cluster, which
	// needs a permission the controller should not have.
	err = r.Secrets.Get(ctx, client.ObjectKey{Namespace: dc.Namespace, Name: secretName(dc)}, secret)
	switch {
	case apierrors.IsNotFound(err):
	case err != nil:
		return r.fail(ctx, dc, err)
	case secret.Annotations[certificateNameAnnotation] == dc.Name:
		if err := r.Secrets.Delete(ctx, secret); err != nil && !apierrors.IsNotFound(err) {
			return r.fail(ctx, dc, fmt.Errorf("delete Secret %s/%s: %w", dc.Namespace, secret.Name, err))
		}
	}

	controllerutil.RemoveFinalizer(dc, finalizerName)
	if err := r.Update(ctx, dc); err != nil {
		if apierrors.IsNotFound(err) {
			return ctrl.Result{}, nil
		}
		return r.fail(ctx, dc, fmt.Errorf("remove the finalizer: %w", err))
	}
	logf.FromContext(ctx).Info("removed the Certificate and its Secret", "domaincertificate", dc.Name, "namespace", dc.Namespace)
	return ctrl.Result{}, nil
}

// ownerReferences makes the Certificate follow its DomainCertificate.
func (r *DomainCertificateReconciler) ownerReferences(dc *v1alpha1.DomainCertificate) []metav1.OwnerReference {
	return []metav1.OwnerReference{{
		APIVersion:         v1alpha1.GroupVersion.String(),
		Kind:               "DomainCertificate",
		Name:               dc.Name,
		UID:                dc.UID,
		Controller:         ptr.To(true),
		BlockOwnerDeletion: ptr.To(true),
	}}
}

// SetupWithManager registers the controller. It watches DomainCertificates and
// the Certificates it owns, so a change cert-manager makes to a Certificate
// is reflected on the DomainCertificate.
func (r *DomainCertificateReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		Named("domaincertificate").
		For(&v1alpha1.DomainCertificate{}).
		Owns(certmanager.NewCertificate()).
		Complete(r)
}

func newCondition(dc *v1alpha1.DomainCertificate, status metav1.ConditionStatus, reason, message string) metav1.Condition {
	return metav1.Condition{
		Type:               v1alpha1.ConditionReady,
		Status:             status,
		Reason:             reason,
		Message:            message,
		ObservedGeneration: dc.Generation,
	}
}

// issuerMatches reports whether the issuer is of the kind this DomainCertificate selects.
func issuerMatches(kind v1alpha1.IssuerKind, issuer *certmanager.ClusterIssuer) bool {
	if kind == v1alpha1.IssuerACME {
		return issuer.IsACME()
	}
	return issuer.IsCA()
}

// requiredIssuerKind names the kind of issuer this DomainCertificate needs.
func requiredIssuerKind(kind v1alpha1.IssuerKind) string {
	if kind == v1alpha1.IssuerACME {
		return "ACME"
	}
	return "CA"
}

// issuerKind names the type of issuer on the ClusterIssuer, for messages.
func issuerKind(issuer *certmanager.ClusterIssuer) string {
	switch {
	case issuer.IsACME():
		return "ACME"
	case issuer.IsCA():
		return "CA"
	case issuer.Spec.SelfSigned != nil:
		return "SelfSigned"
	default:
		return "different"
	}
}

// describeCondition renders a cert-manager condition for a message.
func describeCondition(cond *certmanager.Condition) string {
	if cond == nil {
		return "no Ready condition yet"
	}
	return withDetail(cond)
}

// withDetail renders " (Reason: message)" when there is something to say.
func withDetail(cond *certmanager.Condition) string {
	if cond == nil || (cond.Reason == "" && cond.Message == "") {
		return ""
	}
	switch {
	case cond.Reason == "":
		return fmt.Sprintf(" (%s)", cond.Message)
	case cond.Message == "":
		return fmt.Sprintf(" (%s)", cond.Reason)
	default:
		return fmt.Sprintf(" (%s: %s)", cond.Reason, cond.Message)
	}
}

func parseTime(value string) *metav1.Time {
	if value == "" {
		return nil
	}
	t, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return nil
	}
	return &metav1.Time{Time: t}
}
