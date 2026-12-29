// Package metrics holds the Prometheus metrics wecert-k8s exports.
//
// Every metric is registered with the controller-runtime registry, so they
// are served next to the Go and controller-runtime metrics on the manager's
// metrics endpoint.
package metrics

import (
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"sigs.k8s.io/controller-runtime/pkg/metrics"
)

// certificateLabels identify one DomainCertificate.
var certificateLabels = []string{"namespace", "name", "issuer"}

var (
	ready = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "wecert_k8s_domaincertificate_ready",
		Help: "1 when the DomainCertificate is Ready, which means its certificate is issued and stored in its Secret. 0 otherwise. The reason label is the reason of the Ready condition.",
	}, append(append([]string{}, certificateLabels...), "reason"))

	notBefore = newTimeGauge("wecert_k8s_domaincertificate_not_before_timestamp_seconds",
		"Start of the validity of the issued certificate, in seconds since the Unix epoch. Absent until the certificate is issued.")

	notAfter = newTimeGauge("wecert_k8s_domaincertificate_not_after_timestamp_seconds",
		"Expiry of the issued certificate, in seconds since the Unix epoch. Absent until the certificate is issued.")

	renewalTime = newTimeGauge("wecert_k8s_domaincertificate_renewal_timestamp_seconds",
		"Time at which cert-manager plans to renew the certificate, in seconds since the Unix epoch. Absent until the certificate is issued.")

	issuerReady = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "wecert_k8s_issuer_ready",
		Help: "1 when the ClusterIssuer is Ready and can issue certificates. 0 when it is not Ready or does not exist. The kind label is private or acme.",
	}, []string{"issuer", "kind"})

	buildInfo = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "wecert_k8s_build_info",
		Help: "Version of the running controller. The value is always 1.",
	}, []string{"version"})
)

func init() {
	metrics.Registry.MustRegister(ready, notBefore, notAfter, renewalTime, issuerReady, buildInfo)
}

func newTimeGauge(name, help string) *prometheus.GaugeVec {
	return prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: name,
		Help: help,
	}, certificateLabels)
}

// Certificate is what the controller knows about one DomainCertificate.
type Certificate struct {
	Namespace string
	Name      string
	// Issuer is the name of the ClusterIssuer that issues the certificate.
	Issuer string
	Ready  bool
	// Reason is the reason of the Ready condition.
	Reason      string
	NotBefore   time.Time
	NotAfter    time.Time
	RenewalTime time.Time
}

// PublishDomainCertificate sets the metrics of one DomainCertificate. A zero
// time means the value is unknown, and its series is removed.
func PublishDomainCertificate(c Certificate) {
	// The issuer is a label. When the DomainCertificate moves to another
	// ClusterIssuer, the series of the previous one would otherwise stay
	// behind until the DomainCertificate is deleted.
	last.Lock()
	if previous, ok := last.issuers[certificateKey{c.Namespace, c.Name}]; ok && previous != c.Issuer {
		removeDomainCertificate(c.Namespace, c.Name, previous)
	}
	last.issuers[certificateKey{c.Namespace, c.Name}] = c.Issuer
	last.Unlock()

	selector := prometheus.Labels{"namespace": c.Namespace, "name": c.Name, "issuer": c.Issuer}
	// The reason is a label, so a series with the previous reason has to go
	// before the new one is set.
	ready.DeletePartialMatch(selector)
	ready.WithLabelValues(c.Namespace, c.Name, c.Issuer, c.Reason).Set(oneOrZero(c.Ready))
	setTime(notBefore, selector, c.NotBefore)
	setTime(notAfter, selector, c.NotAfter)
	setTime(renewalTime, selector, c.RenewalTime)
}

// certificateKey identifies a DomainCertificate for the bookkeeping of issuers.
type certificateKey struct {
	namespace string
	name      string
}

// publishedIssuers remembers which issuer each DomainCertificate was last
// published with.
type publishedIssuers struct {
	sync.Mutex
	issuers map[certificateKey]string
}

var last = &publishedIssuers{issuers: map[certificateKey]string{}}

// RemoveDomainCertificate deletes every series of one DomainCertificate.
func RemoveDomainCertificate(namespace, name, issuer string) {
	last.Lock()
	delete(last.issuers, certificateKey{namespace, name})
	last.Unlock()
	removeDomainCertificate(namespace, name, issuer)
}

func removeDomainCertificate(namespace, name, issuer string) {
	selector := prometheus.Labels{"namespace": namespace, "name": name, "issuer": issuer}
	ready.DeletePartialMatch(selector)
	notBefore.DeletePartialMatch(selector)
	notAfter.DeletePartialMatch(selector)
	renewalTime.DeletePartialMatch(selector)
}

// PublishIssuer sets whether a ClusterIssuer can issue certificates. kind is
// private or acme.
func PublishIssuer(name, kind string, ready bool) {
	issuerReady.DeletePartialMatch(prometheus.Labels{"issuer": name})
	issuerReady.WithLabelValues(name, kind).Set(oneOrZero(ready))
}

// RemoveIssuer deletes the series of a ClusterIssuer.
func RemoveIssuer(name string) {
	issuerReady.DeletePartialMatch(prometheus.Labels{"issuer": name})
}

// SetBuildInfo records the version of the running controller.
func SetBuildInfo(version string) {
	buildInfo.Reset()
	buildInfo.WithLabelValues(version).Set(1)
}

func setTime(gauge *prometheus.GaugeVec, selector prometheus.Labels, value time.Time) {
	if value.IsZero() {
		gauge.DeletePartialMatch(selector)
		return
	}
	gauge.WithLabelValues(selector["namespace"], selector["name"], selector["issuer"]).Set(float64(value.Unix()))
}

func oneOrZero(b bool) float64 {
	if b {
		return 1
	}
	return 0
}
