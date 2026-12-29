package console

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/JerryZ529/wecert-k8s/api/v1alpha1"
	"github.com/JerryZ529/wecert-k8s/internal/controller/certmanager"
)

// maxRequestBytes bounds the body of a create request.
const maxRequestBytes = 64 << 10

// maxEvents is the number of events the detail view returns.
const maxEvents = 30

// page serves the console. With ?snapshot=1 and a valid token the current
// data is written into the page, which makes it a snapshot that works offline.
func (s *Server) page(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; connect-src 'self'; frame-ancestors 'none'")

	snapshot := "null"
	if r.URL.Query().Has("snapshot") {
		if !s.authorized(r) {
			http.Error(w, "a valid token is required for a snapshot", http.StatusUnauthorized)
			return
		}
		data, err := s.inventoryData(r.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		var encoded bytes.Buffer
		// The encoder escapes <, > and &, so the data cannot close the script element.
		if err := json.NewEncoder(&encoded).Encode(snapshotData{GeneratedAt: time.Now().UTC().Format(time.RFC3339), Inventory: data}); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		snapshot = encoded.String()
	}
	_, _ = io.WriteString(w, strings.Replace(consoleHTML, snapshotPlaceholder, snapshot, 1))
}

// inventory returns everything the console lists.
func (s *Server) inventory(w http.ResponseWriter, r *http.Request) {
	data, err := s.inventoryData(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, errorBody{err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, data)
}

type inventoryData struct {
	GeneratedAt        string                  `json:"generatedAt"`
	DomainCertificates []domainCertificateView `json:"domainCertificates"`
	Issuers            []issuerView            `json:"issuers"`
	RootCA             rootCAView              `json:"rootCa"`
}

// snapshotData is what a snapshot embeds in the page.
type snapshotData struct {
	GeneratedAt string        `json:"generatedAt"`
	Inventory   inventoryData `json:"inventory"`
}

func (s *Server) inventoryData(ctx context.Context) (inventoryData, error) {
	data := inventoryData{
		GeneratedAt:        time.Now().UTC().Format(time.RFC3339),
		DomainCertificates: []domainCertificateView{},
		Issuers:            []issuerView{},
	}
	var list v1alpha1.DomainCertificateList
	if err := s.opts.Cached.List(ctx, &list); err != nil {
		return data, fmt.Errorf("list DomainCertificates: %w", err)
	}
	for i := range list.Items {
		data.DomainCertificates = append(data.DomainCertificates, newDomainCertificateView(&list.Items[i]))
	}
	sort.Slice(data.DomainCertificates, func(i, j int) bool {
		a, b := data.DomainCertificates[i], data.DomainCertificates[j]
		if a.Namespace != b.Namespace {
			return a.Namespace < b.Namespace
		}
		return a.Name < b.Name
	})
	for _, name := range []string{s.opts.PrivateIssuerName, s.opts.ACMEIssuerName} {
		data.Issuers = append(data.Issuers, s.issuerView(ctx, name))
	}
	data.RootCA = s.rootCAView(ctx)
	return data, nil
}

// domainCertificateView is one DomainCertificate as the console shows it.
type domainCertificateView struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	// Issuer is private or acme.
	Issuer string `json:"issuer"`
	// IssuerName is the name of the ClusterIssuer.
	IssuerName      string   `json:"issuerName"`
	Ready           bool     `json:"ready"`
	Reason          string   `json:"reason"`
	Message         string   `json:"message,omitempty"`
	SecretName      string   `json:"secretName"`
	DNSNames        []string `json:"dnsNames"`
	Usages          []string `json:"usages,omitempty"`
	NotAfter        string   `json:"notAfter,omitempty"`
	RenewalTime     string   `json:"renewalTime,omitempty"`
	LastFailureTime string   `json:"lastFailureTime,omitempty"`
	CreatedAt       string   `json:"createdAt,omitempty"`
}

func newDomainCertificateView(dc *v1alpha1.DomainCertificate) domainCertificateView {
	view := domainCertificateView{
		Namespace: dc.Namespace,
		Name:      dc.Name,
		Issuer:    string(dc.Spec.Issuer),
		DNSNames:  dc.Spec.DNSNames,
	}
	if view.DNSNames == nil {
		view.DNSNames = []string{}
	}
	for _, usage := range dc.Spec.Usages {
		view.Usages = append(view.Usages, string(usage))
	}
	if dc.Status.IssuerRef != nil {
		view.IssuerName = dc.Status.IssuerRef.Name
	}
	switch {
	case dc.Status.SecretName != "":
		view.SecretName = dc.Status.SecretName
	case dc.Spec.SecretName != "":
		view.SecretName = dc.Spec.SecretName
	default:
		view.SecretName = dc.Name + "-tls"
	}
	if condition := meta.FindStatusCondition(dc.Status.Conditions, v1alpha1.ConditionReady); condition != nil {
		view.Ready = condition.Status == metav1.ConditionTrue
		view.Reason = condition.Reason
		view.Message = condition.Message
	} else {
		view.Reason = "Unknown"
		view.Message = "The controller has not reported on this DomainCertificate yet."
	}
	view.NotAfter = formatTime(dc.Status.NotAfter)
	view.RenewalTime = formatTime(dc.Status.RenewalTime)
	view.LastFailureTime = formatTime(dc.Status.LastFailureTime)
	if !dc.CreationTimestamp.IsZero() {
		view.CreatedAt = dc.CreationTimestamp.UTC().Format(time.RFC3339)
	}
	return view
}

// issuerView is one of the ClusterIssuers the chart creates.
type issuerView struct {
	Name    string   `json:"name"`
	Kind    string   `json:"kind"`
	Type    string   `json:"type"`
	Ready   bool     `json:"ready"`
	Message string   `json:"message,omitempty"`
	Server  string   `json:"server,omitempty"`
	Profile string   `json:"profile,omitempty"`
	Email   string   `json:"email,omitempty"`
	Solvers []string `json:"solvers,omitempty"`
}

func (s *Server) issuerView(ctx context.Context, name string) issuerView {
	view := issuerView{Name: name, Kind: "private", Type: "missing",
		Message: "The ClusterIssuer does not exist. Install or upgrade the wecert-k8s chart."}
	if name == s.opts.ACMEIssuerName {
		view.Kind = "acme"
	}
	issuer, err := certmanager.GetClusterIssuer(ctx, s.opts.Cached, name)
	if err != nil {
		if !apierrors.IsNotFound(err) {
			view.Type = "unknown"
			view.Message = err.Error()
		}
		return view
	}
	switch {
	case issuer.IsACME():
		view.Type = "ACME"
		acme := issuer.Spec.ACME
		view.Server = acme.Server
		view.Profile = acme.Profile
		view.Email = acme.Email
		for _, solver := range acme.Solvers {
			switch {
			case solver.DNS01 != nil:
				view.Solvers = append(view.Solvers, "dns01")
			case solver.HTTP01 != nil:
				view.Solvers = append(view.Solvers, "http01")
			}
		}
	case issuer.IsCA():
		view.Type = "CA"
	case issuer.Spec.SelfSigned != nil:
		view.Type = "SelfSigned"
	}
	if condition := issuer.ReadyCondition(); condition != nil {
		view.Ready = condition.IsTrue()
		view.Message = condition.Message
	}
	return view
}

// rootCAView says whether the private root CA exists.
type rootCAView struct {
	Available bool   `json:"available"`
	NotAfter  string `json:"notAfter,omitempty"`
}

func (s *Server) rootCAView(ctx context.Context) rootCAView {
	pemBytes, err := s.rootCAPem(ctx)
	if err != nil {
		return rootCAView{}
	}
	if certificate := parseCertificate(pemBytes); certificate != nil {
		return rootCAView{Available: true, NotAfter: certificate.NotAfter}
	}
	return rootCAView{}
}

// rootCAPem returns the root certificate, or an error when the Secret does not exist.
func (s *Server) rootCAPem(ctx context.Context) ([]byte, error) {
	secret := &corev1.Secret{}
	key := client.ObjectKey{Namespace: s.opts.RootCANamespace, Name: s.opts.RootCASecretName}
	if err := s.opts.Direct.Get(ctx, key, secret); err != nil {
		return nil, err
	}
	return secret.Data["ca.crt"], nil
}

// detail returns one DomainCertificate with its certificate and events.
func (s *Server) detail(w http.ResponseWriter, r *http.Request) {
	namespace, name := r.PathValue("namespace"), r.PathValue("name")

	var dc v1alpha1.DomainCertificate
	if err := s.opts.Cached.Get(r.Context(), client.ObjectKey{Namespace: namespace, Name: name}, &dc); err != nil {
		writeJSON(w, statusFor(err), errorBody{err.Error()})
		return
	}
	view := detailView{domainCertificateView: newDomainCertificateView(&dc), Conditions: []conditionView{}, Events: []eventView{}}
	for _, condition := range dc.Status.Conditions {
		view.Conditions = append(view.Conditions, conditionView{
			Type: condition.Type, Status: string(condition.Status), Reason: condition.Reason,
			Message: condition.Message, LastTransitionTime: formatTime(&condition.LastTransitionTime),
		})
	}

	secret := &corev1.Secret{}
	err := s.opts.Direct.Get(r.Context(), client.ObjectKey{Namespace: namespace, Name: view.SecretName}, secret)
	switch {
	case apierrors.IsNotFound(err):
	case err != nil:
		writeJSON(w, http.StatusInternalServerError, errorBody{err.Error()})
		return
	default:
		view.SecretPresent = true
		view.Certificate = parseCertificate(secret.Data["tls.crt"])
	}

	// Events are filtered here and not with a field selector: that selector
	// only works against an index the real API server has and a fake client lacks.
	var events corev1.EventList
	if err := s.opts.Direct.List(r.Context(), &events, client.InNamespace(namespace)); err != nil {
		writeJSON(w, http.StatusInternalServerError, errorBody{err.Error()})
		return
	}
	for i := range events.Items {
		event := events.Items[i]
		if event.InvolvedObject.Namespace == namespace && event.InvolvedObject.Name == name {
			view.Events = append(view.Events, eventView{
				Type: event.Type, Reason: event.Reason, Message: event.Message,
				LastTimestamp: formatTime(&event.LastTimestamp), ObjectKind: event.InvolvedObject.Kind,
			})
		}
	}
	// The newest first, then at most maxEvents.
	sort.Slice(view.Events, func(i, j int) bool { return view.Events[i].LastTimestamp > view.Events[j].LastTimestamp })
	if len(view.Events) > maxEvents {
		view.Events = view.Events[:maxEvents]
	}
	writeJSON(w, http.StatusOK, view)
}

type detailView struct {
	domainCertificateView
	Conditions    []conditionView  `json:"conditions"`
	SecretPresent bool             `json:"secretPresent"`
	Certificate   *certificateView `json:"certificate,omitempty"`
	Events        []eventView      `json:"events"`
}

type conditionView struct {
	Type               string `json:"type"`
	Status             string `json:"status"`
	Reason             string `json:"reason"`
	Message            string `json:"message"`
	LastTransitionTime string `json:"lastTransitionTime,omitempty"`
}

// certificateView is what the issued certificate says about itself.
// The private key is never read.
type certificateView struct {
	Subject    string   `json:"subject"`
	CommonName string   `json:"commonName,omitempty"`
	Issuer     string   `json:"issuer"`
	DNSNames   []string `json:"dnsNames"`
	NotBefore  string   `json:"notBefore"`
	NotAfter   string   `json:"notAfter"`
	Serial     string   `json:"serial"`
}

type eventView struct {
	Type          string `json:"type"`
	Reason        string `json:"reason"`
	Message       string `json:"message"`
	LastTimestamp string `json:"lastTimestamp,omitempty"`
	ObjectKind    string `json:"objectKind"`
}

func parseCertificate(pemBytes []byte) *certificateView {
	block, _ := pem.Decode(pemBytes)
	if block == nil {
		return nil
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return nil
	}
	view := &certificateView{
		Subject:    cert.Subject.String(),
		CommonName: cert.Subject.CommonName,
		Issuer:     cert.Issuer.String(),
		DNSNames:   cert.DNSNames,
		NotBefore:  cert.NotBefore.UTC().Format(time.RFC3339),
		NotAfter:   cert.NotAfter.UTC().Format(time.RFC3339),
		Serial:     cert.SerialNumber.Text(16),
	}
	if view.DNSNames == nil {
		view.DNSNames = []string{}
	}
	return view
}

// createRequest is the body of a create request.
type createRequest struct {
	Namespace   string   `json:"namespace"`
	Name        string   `json:"name"`
	DNSNames    []string `json:"dnsNames"`
	Issuer      string   `json:"issuer"`
	SecretName  string   `json:"secretName,omitempty"`
	CommonName  string   `json:"commonName,omitempty"`
	Usages      []string `json:"usages,omitempty"`
	Duration    string   `json:"duration,omitempty"`
	RenewBefore string   `json:"renewBefore,omitempty"`
}

// create makes a DomainCertificate. The CRD validates what the API server
// receives, so an invalid request comes back with the API server's message.
func (s *Server) create(w http.ResponseWriter, r *http.Request) {
	var request createRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBytes)).Decode(&request); err != nil {
		writeJSON(w, http.StatusBadRequest, errorBody{fmt.Sprintf("The request body is not valid JSON: %v", err)})
		return
	}
	dc, err := request.domainCertificate()
	if err != nil {
		writeJSON(w, http.StatusBadRequest, errorBody{err.Error()})
		return
	}
	if err := s.opts.Direct.Create(r.Context(), dc); err != nil {
		writeJSON(w, statusFor(err), errorBody{err.Error()})
		return
	}
	writeJSON(w, http.StatusCreated, newDomainCertificateView(dc))
}

func (request createRequest) domainCertificate() (*v1alpha1.DomainCertificate, error) {
	if strings.TrimSpace(request.Namespace) == "" || strings.TrimSpace(request.Name) == "" || len(request.DNSNames) == 0 {
		return nil, errors.New("namespace, name and at least one dnsName are required")
	}
	dc := &v1alpha1.DomainCertificate{
		ObjectMeta: metav1.ObjectMeta{Name: request.Name, Namespace: request.Namespace},
		Spec: v1alpha1.DomainCertificateSpec{
			Issuer:     v1alpha1.IssuerKind(request.Issuer),
			DNSNames:   request.DNSNames,
			SecretName: request.SecretName,
			CommonName: request.CommonName,
		},
	}
	for _, usage := range request.Usages {
		dc.Spec.Usages = append(dc.Spec.Usages, v1alpha1.KeyUsage(usage))
	}
	for field, value := range map[string]string{"duration": request.Duration, "renewBefore": request.RenewBefore} {
		if value == "" {
			continue
		}
		duration, err := time.ParseDuration(value)
		if err != nil {
			return nil, fmt.Errorf("%s %q is not a valid duration such as 2160h", field, value)
		}
		if field == "duration" {
			dc.Spec.Duration = &metav1.Duration{Duration: duration}
		} else {
			dc.Spec.RenewBefore = &metav1.Duration{Duration: duration}
		}
	}
	return dc, nil
}

// delete removes a DomainCertificate. Its Certificate and Secret go with it.
func (s *Server) delete(w http.ResponseWriter, r *http.Request) {
	dc := &v1alpha1.DomainCertificate{ObjectMeta: metav1.ObjectMeta{
		Namespace: r.PathValue("namespace"), Name: r.PathValue("name"),
	}}
	if err := s.opts.Direct.Delete(r.Context(), dc); err != nil {
		writeJSON(w, statusFor(err), errorBody{err.Error()})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// rootCA returns the private root certificate for distribution to clients.
func (s *Server) rootCA(w http.ResponseWriter, r *http.Request) {
	pemBytes, err := s.rootCAPem(r.Context())
	switch {
	case apierrors.IsNotFound(err):
		writeJSON(w, http.StatusNotFound, errorBody{"The root CA does not exist. Enable privateCa in the wecert-k8s chart and wait for the root certificate to be issued."})
		return
	case err != nil:
		writeJSON(w, http.StatusInternalServerError, errorBody{err.Error()})
		return
	case len(pemBytes) == 0:
		writeJSON(w, http.StatusNotFound, errorBody{"The root CA Secret has no ca.crt."})
		return
	}
	w.Header().Set("Content-Type", "application/x-pem-file")
	w.Header().Set("Content-Disposition", `attachment; filename="wecert-root-ca.crt"`)
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(pemBytes)
}

// statusFor maps an API server error to an HTTP status for the console.
func statusFor(err error) int {
	switch {
	case apierrors.IsNotFound(err):
		return http.StatusNotFound
	case apierrors.IsAlreadyExists(err):
		return http.StatusConflict
	case apierrors.IsInvalid(err), apierrors.IsBadRequest(err), apierrors.IsForbidden(err):
		return http.StatusBadRequest
	}
	return http.StatusInternalServerError
}

func formatTime(value *metav1.Time) string {
	if value == nil || value.IsZero() {
		return ""
	}
	return value.UTC().Format(time.RFC3339)
}
