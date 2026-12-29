# wecert-k8s

[简体中文](README.zh-CN.md) | **English**

Issues and manages certificates for domain names in Kubernetes. Certificates are issued and renewed by [cert-manager](https://cert-manager.io) and stored in `kubernetes.io/tls` Secrets, for workloads that mount the Secret, for a service mesh or for Gateway API.

| `spec.issuer` | Source | Use it for |
|---|---|---|
| `private` | The cluster's own private CA | Internal names, client certificates (mTLS). Not trusted by browsers until the root CA is distributed. |
| `acme` | Let's Encrypt (DNS-01) | Public names, including wildcards. Trusted by browsers. |

## How it works

Create a `DomainCertificate`:

```yaml
apiVersion: wecert.io/v1alpha1
kind: DomainCertificate
metadata:
  name: example-com
  namespace: prod
spec:
  dnsNames: ["example.com", "www.example.com"]
  issuer: acme
```

1. The controller turns it into a cert-manager `Certificate` in the same namespace.
2. cert-manager issues the certificate into a Secret (`example-com-tls` above) and renews it before it expires.
3. The controller mirrors the cert-manager status onto the `status` of the `DomainCertificate`.

Changing the `spec`, for example adding a name, issues a new certificate. Deleting the `DomainCertificate` deletes the `Certificate` and its Secret.

## Install

Prerequisites:

- Kubernetes 1.32 or later, as required by cert-manager 1.20 and later.
- Helm 3 or 4.
- For `issuer: acme`: a domain hosted in DNSPod, and a Tencent Cloud API key that can create, list and delete DNSPod records.

Install in this order:

1. Install cert-manager. The cert-manager project asks that it is never embedded as a sub-chart.

   ```bash
   make install-cert-manager        # v1.21.4 by default
   ```

2. Install the DNSPod ACME webhook and create the Secret that holds the API key. See [docs/tke.zh-CN.md](docs/tke.zh-CN.md) (Chinese).

3. Install this chart.

   ```bash
   cat > values.yaml <<'EOF'
   acme:
     email: ops@example.com      # required: the CA sends expiry notices here
   EOF
   make install VALUES_FILE=values.yaml
   ```

   The image is `ghcr.io/jerryz529/wecert-k8s`. When the cluster pulls it slowly, point `image.repository` at a mirror.

4. Wait for the issuers:

   ```bash
   kubectl get clusterissuer
   ```

The ACME issuer points at the Let's Encrypt staging environment, whose certificates are not trusted by browsers. Once issuing works, set `acme.server` to `https://acme-v02.api.letsencrypt.org/directory` and run `make install` again.

## Use

```bash
kubectl apply -f examples/acme-wildcard.yaml
kubectl get domaincertificates -A
```

```text
NAMESPACE   NAME         READY   SECRET             ISSUER   NOT AFTER
prod        example-com  True    example-com-tls    acme     2027-03-28T...
```

Once issued, the Secret holds `tls.crt`, `tls.key` and `ca.crt`:

```bash
kubectl get secret example-com-tls -n prod
```

Clients trust certificates from the private CA only after they have the root certificate:

```bash
kubectl get secret wecert-root-ca -n cert-manager \
  -o jsonpath='{.data.ca\.crt}' | base64 -d > ca.crt
```

`examples/nginx-tls-test.yaml` is a test service for checking a Secret without going through an ingress.

## Reference

### `spec`

| Field | Required | Description |
|---|---|---|
| `dnsNames` | yes | The names the certificate covers. A wildcard is only allowed as the leftmost label, for example `*.example.com`. |
| `issuer` | yes | `private` or `acme`. |
| `secretName` | no | The Secret the certificate is stored in. Default: `<name>-tls`. |
| `commonName` | no | The CN of the certificate, at most 64 characters. TLS clients check `dnsNames`. |
| `duration` | no | The lifetime of the certificate, for example `2160h`. Only valid with `issuer: private`. |
| `renewBefore` | no | How long before expiry the certificate is renewed, for example `720h`. Only valid with `issuer: private`. |
| `usages` | no | The usages of the certificate. Empty means a TLS server certificate. Set `["client auth"]` for a client certificate, which requires `issuer: private`. |
| `privateKey` | no | `algorithm` (`ECDSA` or `RSA`) and `size`. Default ECDSA 256. |

With `issuer: acme` no lifetime is set: Let's Encrypt decides it, and cert-manager renews the certificate two thirds of the way through it.

### `status`

| Field | Description |
|---|---|
| `conditions` | The `Ready` condition. `True` once the certificate is issued and stored in its Secret. |
| `notAfter`, `renewalTime`, `lastFailureTime` | Expiry, planned renewal time and the time of the last failed issuance. |
| `secretName`, `issuerRef` | The Secret the certificate is stored in and the ClusterIssuer that issues it. |

Reasons of a `False` `Ready` condition:

| Reason | Meaning and what to do |
|---|---|
| `Issuing` | cert-manager is issuing the certificate. |
| `CertificateNotReady` | cert-manager reports that issuing failed. Run `kubectl describe certificate <name> -n <namespace>`. |
| `IssuerNotReady` | The ClusterIssuer does not exist or is not Ready yet. Run `kubectl describe clusterissuer <name>`. The controller looks again every 30 seconds. |
| `IssuerMismatch` | The ClusterIssuer is not of the kind `issuer` selects. Check the `issuerName` settings of the chart. |
| `WildcardNeedsDNS01` | A name is a wildcard, and the ACME issuer has no DNS-01 solver. |
| `ClientCertNeedsPrivateCA` | `issuer: acme` cannot issue client certificates. Use `issuer: private`. |
| `TooManyNamesForProfile` | With the `tlsserver` or `shortlived` ACME profile a certificate has at most 25 names. |
| `InvalidKeySpec` | The private key algorithm and size do not go together. |
| `CertificateConflict` | A `Certificate` with this name exists that this `DomainCertificate` does not own. |
| `ReconcileError` | The controller hit an error. The message says which. The controller retries. |

## Configuration

The main values:

| Value | Default | Description |
|---|---|---|
| `image.repository`, `image.tag` | `ghcr.io/jerryz529/wecert-k8s` | The controller image. `tag` defaults to the chart's `appVersion`. |
| `privateCa.enabled` | `true` | Whether to create the private CA. |
| `privateCa.issuerName` | `wecert-private-ca` | The ClusterIssuer behind `issuer: private`. |
| `privateCa.commonName`, `duration`, `keyAlgorithm`, `keySize` | `wecert-k8s Root CA`, `87600h`, `ECDSA`, `384` | The root CA. Its key stays the same when the root certificate is renewed. |
| `acme.enabled` | `true` | Whether to create the ACME issuer. |
| `acme.issuerName` | `wecert-acme` | The ClusterIssuer behind `issuer: acme`. |
| `acme.server` | Let's Encrypt staging | The ACME directory. |
| `acme.email` | none, required when enabled | The address the CA sends expiry notices to. |
| `acme.profile` | empty, which is `classic` | The Let's Encrypt certificate profile: `tlsserver` or `shortlived`. See [docs/lets-encrypt.zh-CN.md](docs/lets-encrypt.zh-CN.md) (Chinese). |
| `acme.solvers` | DNS-01 through the DNSPod webhook | The ACME solvers. Must match the webhook installed in the cluster. |
| `certManagerNamespace` | `cert-manager` | The namespace cert-manager is installed in. The root CA Secret is created there. |
| `metrics.serviceMonitor` | enabled, every 30s | The ServiceMonitor of the controller's metrics. It is created only when the cluster has the `monitoring.coreos.com` API. `labels` let a Prometheus instance select it. |
| `metrics.certManagerServiceMonitor.enabled` | `true` | Whether the metrics cert-manager exposes on port 9402 are collected too. |
| `prometheusRule` | enabled | The alert rules, as a PrometheusRule. Also created only when the cluster has the `monitoring.coreos.com` API. |
| `console.enabled`, `console.token` | disabled | The console. Enabling it requires a token of at least 16 characters. |

## Metrics and alerts

The controller serves Prometheus metrics on port 8080 of its container, at `/metrics`.

| Metric | Type | Labels | Meaning |
|---|---|---|---|
| `wecert_k8s_domaincertificate_ready` | Gauge | `namespace`, `name`, `issuer`, `reason` | 1 when the DomainCertificate is Ready. `reason` is the reason of the Ready condition. |
| `wecert_k8s_domaincertificate_not_before_timestamp_seconds` | Gauge | `namespace`, `name`, `issuer` | Start of the certificate's validity. Absent until the certificate is issued. |
| `wecert_k8s_domaincertificate_not_after_timestamp_seconds` | Gauge | `namespace`, `name`, `issuer` | Expiry of the certificate. Absent until the certificate is issued. |
| `wecert_k8s_domaincertificate_renewal_timestamp_seconds` | Gauge | `namespace`, `name`, `issuer` | The time at which cert-manager plans to renew the certificate. |
| `wecert_k8s_issuer_ready` | Gauge | `issuer`, `kind` | Whether the ClusterIssuer is Ready. `kind` is `private` or `acme`. 0 when the issuer does not exist. |
| `wecert_k8s_build_info` | Gauge | `version` | The version of the controller. The value is always 1. |

The controller-runtime metrics are served as well, for example `controller_runtime_reconcile_errors_total` and the reconcile duration.

The chart creates a Service and a ServiceMonitor for the metrics. Tencent Cloud Prometheus collects them once its instance is associated with the cluster. The alert rules are created as a PrometheusRule. The same rules are in `deploy/prometheus/wecert-k8s-alerts.yaml` for environments that do not use PrometheusRule.

| Alert | Fires when | For | Meaning and what to do |
|---|---|---|---|
| `WecertK8sDomainCertificateRefused` | Not Ready for a reason other than `Issuing` | 15m | The request was refused. Change the DomainCertificate or the issuer. |
| `WecertK8sDomainCertificateStuckIssuing` | Issuing all the time | 1h | cert-manager has not managed to issue the certificate. |
| `WecertK8sDomainCertificateExpiring` | Less than a quarter of the lifetime is left | 30m | The certificate expires soon and has not been renewed. |
| `WecertK8sDomainCertificateRenewalOverdue` | Six hours past the planned renewal time | 30m | The renewal did not happen when it was planned. |
| `WecertK8sDomainCertificateExpired` | Past the expiry time | now | The certificate has expired. Critical. |
| `WecertK8sIssuerNotReady` | An issuer is not Ready | 15m | The ClusterIssuer is unusable or missing. |
| `WecertK8sControllerAbsent` | No metrics from the controller | 10m | The controller is not running, or its metrics are not collected. Critical. |
| `WecertK8sReconcileErrors` | Reconcile errors in the last 30 minutes | 30m | The controller keeps failing. Check its log. |

The steps for Tencent Cloud Prometheus are in [docs/observability.zh-CN.md](docs/observability.zh-CN.md) (Chinese). What is left for the operator to do after the deployment is listed in [docs/next-steps.zh-CN.md](docs/next-steps.zh-CN.md) (Chinese).

## Console

The console is a page built into the controller for viewing and managing certificates. It is served inside the cluster only, protected by a token, and reached through a port-forward.

1. Generate a token of at least 16 characters and set it in the values:

   ```yaml
   console:
     enabled: true
     token: "<the output of openssl rand -hex 32>"
   ```

   Anyone who has the token can read the inventory of certificates in the cluster and create and delete DomainCertificates. Treat it as a credential.

2. Run `make install`, then forward the port:

   ```bash
   kubectl port-forward -n wecert-system svc/wecert-k8s-console 8082:8082
   ```

3. Open `http://127.0.0.1:8082/console` in a browser and enter the token.

The page shows:

- The state of the issuers: whether the private CA and ACME are Ready, and the ACME server, profile and solvers.
- The list of certificates, with search and filters by namespace, issuer and status.
- The details of a certificate: its state, its names, the certificate in the Secret (issuer, validity, serial) and its events. The private key is never read.
- Creating and deleting a DomainCertificate, and downloading the root CA.

The page is written in Chinese.

A snapshot of the page works offline:

```bash
curl -H "Authorization: Bearer $TOKEN" 'http://127.0.0.1:8082/console?snapshot=1' -o console.html
```

Every API request carries the token as `Authorization: Bearer <token>` or `X-Wecert-Token`:

| Method | Path | Purpose |
|---|---|---|
| GET | `/api/inventory` | Every certificate and the state of the issuers. |
| GET | `/api/domaincertificates/{namespace}/{name}` | The details of one certificate. |
| POST | `/api/domaincertificates` | Create a DomainCertificate. |
| DELETE | `/api/domaincertificates/{namespace}/{name}` | Delete a DomainCertificate. |
| GET | `/api/root-ca` | The private root CA as PEM. |

## Logging

The controller writes JSON logs to stdout. Each line has the time, the level and the message, with identifying fields such as `domaincertificate`, `namespace` and `issuer`.

A line is written when:

- The cert-manager Certificate is created or updated, and when it and its Secret are removed on deletion.
- The status or the reason of the Ready condition changes. The line has the previous reason, the new one and the message. An unchanged state is not logged again.
- A reconciliation fails.
- The console handles a request: method, path, status and duration. The token never appears in the log.

To see every reconciliation while investigating, raise the log level and install again:

```yaml
extraArgs:
  - --zap-log-level=debug
```

To read the recent lines:

```bash
kubectl logs -n wecert-system deploy/wecert-k8s --since=1h | grep status
```

On TKE the container's stdout can be collected by the log service CLS. Turn on log collection for the cluster and include the `wecert-system` namespace, and the lines can be searched by their JSON fields.

## Permissions

- The controller only changes `Certificate` objects it owns. When a `Certificate` of the same name exists that this `DomainCertificate` does not own, it is left alone and `CertificateConflict` is reported.
- cert-manager leaves the Secret in place when a `Certificate` is deleted, so the controller deletes it. It only deletes a Secret that cert-manager marked as belonging to that `DomainCertificate`; other Secrets with the same name are kept.
- The console works through the controller's service account: it reads the certificates in Secrets and the events, and it creates and deletes DomainCertificates. It never reads a private key.
- The whole cluster shares one Let's Encrypt account. Every namespace that can create a `DomainCertificate` spends the same rate limit. Use RBAC to decide who may create the resource.
- Notes for Tencent Kubernetes Engine, including its CLB-backed ingress and Private DNS, are in [docs/tke.zh-CN.md](docs/tke.zh-CN.md) (Chinese).

## Relationship with wecert

[wecert](https://github.com/susunola/wecert) is built for deployments where TLS terminates at Tencent Cloud CLB: it uploads certificates to Tencent Cloud SSL and rebinds the load balancer. `wecert-k8s` is built for deployments where TLS terminates inside the cluster: it stores certificates in Secrets. The two can be used together.

## Development

```bash
make help            # list every target
make build           # build the controller into bin/manager
make test            # unit tests
make manifests       # generate the CRD and deepcopy code, and copy the CRD into the chart
make helm-lint       # lint and render the chart
make alerts          # render the alert rules of the chart into a plain rules file
make test-envtest    # integration test; set KUBEBUILDER_ASSETS first
```

After changing `api/v1alpha1`, run `make manifests` and commit the generated files. To change an alert, edit `templates/prometheusrule.yaml` in the chart, run `make alerts` and commit the generated file.

## License

[MIT](LICENSE)
