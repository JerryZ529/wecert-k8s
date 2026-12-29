package metrics

import (
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
)

var issued = time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)

func TestPublishDomainCertificate(t *testing.T) {
	c := Certificate{Namespace: "prod", Name: "web", Issuer: "wecert-private-ca", Ready: true, Reason: "Ready",
		NotBefore: issued, NotAfter: issued.AddDate(0, 3, 0), RenewalTime: issued.AddDate(0, 2, 0)}
	t.Cleanup(func() { RemoveDomainCertificate(c.Namespace, c.Name, c.Issuer) })

	PublishDomainCertificate(c)

	if got := testutil.ToFloat64(ready.WithLabelValues("prod", "web", "wecert-private-ca", "Ready")); got != 1 {
		t.Errorf("ready = %v, want 1", got)
	}
	if got := testutil.ToFloat64(notAfter.WithLabelValues("prod", "web", "wecert-private-ca")); got != float64(issued.AddDate(0, 3, 0).Unix()) {
		t.Errorf("not_after = %v, want the expiry time", got)
	}
	if got := testutil.ToFloat64(renewalTime.WithLabelValues("prod", "web", "wecert-private-ca")); got != float64(issued.AddDate(0, 2, 0).Unix()) {
		t.Errorf("renewal_time = %v, want the renewal time", got)
	}
}

func TestPublishDomainCertificateReplacesTheReasonSeries(t *testing.T) {
	base := Certificate{Namespace: "prod", Name: "web", Issuer: "wecert-acme"}
	t.Cleanup(func() { RemoveDomainCertificate(base.Namespace, base.Name, base.Issuer) })

	PublishDomainCertificate(Certificate{Namespace: base.Namespace, Name: base.Name, Issuer: base.Issuer, Ready: false, Reason: "Issuing"})
	PublishDomainCertificate(Certificate{Namespace: base.Namespace, Name: base.Name, Issuer: base.Issuer, Ready: false, Reason: "IssuerMismatch"})

	if got := testutil.CollectAndCount(ready); got != 1 {
		t.Errorf("ready series = %d, want 1: the series with the previous reason must be gone", got)
	}
	if got := testutil.ToFloat64(ready.WithLabelValues("prod", "web", "wecert-acme", "IssuerMismatch")); got != 0 {
		t.Errorf("ready for the new reason = %v, want 0", got)
	}
}

func TestPublishDomainCertificateRemovesUnknownTimes(t *testing.T) {
	c := Certificate{Namespace: "prod", Name: "web", Issuer: "wecert-private-ca", NotAfter: issued}
	RemoveDomainCertificate(c.Namespace, c.Name, c.Issuer)
	PublishDomainCertificate(c)
	PublishDomainCertificate(Certificate{Namespace: c.Namespace, Name: c.Name, Issuer: c.Issuer, Reason: "Issuing"})

	if got := testutil.CollectAndCount(notAfter); got != 0 {
		t.Errorf("not_after series = %d, want 0 while no certificate is issued", got)
	}
}

func TestPublishDomainCertificateRemovesTheSeriesOfAPreviousIssuer(t *testing.T) {
	first := Certificate{Namespace: "prod", Name: "web", Issuer: "wecert-private-ca", Reason: "Ready", NotAfter: issued}
	second := Certificate{Namespace: "prod", Name: "web", Issuer: "wecert-acme", Reason: "Issuing"}
	t.Cleanup(func() {
		RemoveDomainCertificate(first.Namespace, first.Name, first.Issuer)
		RemoveDomainCertificate(second.Namespace, second.Name, second.Issuer)
	})

	PublishDomainCertificate(first)
	PublishDomainCertificate(second)

	if got := testutil.CollectAndCount(ready); got != 1 {
		t.Errorf("ready series = %d, want 1: the series of the previous issuer must be gone", got)
	}
	if got := testutil.CollectAndCount(notAfter); got != 0 {
		t.Errorf("not_after series = %d, want 0: the certificate of the previous issuer is no longer reported", got)
	}
}

func TestRemoveDomainCertificate(t *testing.T) {
	c := Certificate{Namespace: "prod", Name: "web", Issuer: "wecert-private-ca", Reason: "Ready",
		NotBefore: issued, NotAfter: issued, RenewalTime: issued}
	PublishDomainCertificate(c)

	RemoveDomainCertificate(c.Namespace, c.Name, c.Issuer)

	for name, gauge := range map[string]prometheus.Collector{
		"ready": ready, "not_before": notBefore, "not_after": notAfter, "renewal_time": renewalTime,
	} {
		if got := testutil.CollectAndCount(gauge); got != 0 {
			t.Errorf("%s series = %d, want 0 after the DomainCertificate is removed", name, got)
		}
	}
}

func TestPublishIssuer(t *testing.T) {
	PublishIssuer("wecert-private-ca", "private", true)
	PublishIssuer("wecert-acme", "acme", false)
	t.Cleanup(func() { RemoveIssuer("wecert-private-ca"); RemoveIssuer("wecert-acme") })

	if got := testutil.ToFloat64(issuerReady.WithLabelValues("wecert-private-ca", "private")); got != 1 {
		t.Errorf("issuer_ready = %v, want 1", got)
	}
	if got := testutil.ToFloat64(issuerReady.WithLabelValues("wecert-acme", "acme")); got != 0 {
		t.Errorf("issuer_ready = %v, want 0", got)
	}

	RemoveIssuer("wecert-acme")
	if got := testutil.CollectAndCount(issuerReady); got != 1 {
		t.Errorf("issuer_ready series = %d, want 1 after removing one issuer", got)
	}
}

func TestSetBuildInfo(t *testing.T) {
	SetBuildInfo("v0.2.0")
	t.Cleanup(buildInfo.Reset)

	if got := testutil.ToFloat64(buildInfo.WithLabelValues("v0.2.0")); got != 1 {
		t.Errorf("build_info = %v, want 1", got)
	}
	if got := testutil.CollectAndCount(buildInfo); got != 1 {
		t.Errorf("build_info series = %d, want 1: a new version must replace the old series", got)
	}
}
