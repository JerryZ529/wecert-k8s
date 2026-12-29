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

## Permissions

- The controller only changes `Certificate` objects it owns. When a `Certificate` of the same name exists that this `DomainCertificate` does not own, it is left alone and `CertificateConflict` is reported.
- cert-manager leaves the Secret in place when a `Certificate` is deleted, so the controller deletes it. It only deletes a Secret that cert-manager marked as belonging to that `DomainCertificate`; other Secrets with the same name are kept.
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
make test-envtest    # integration test; set KUBEBUILDER_ASSETS first
```

After changing `api/v1alpha1`, run `make manifests` and commit the generated files.

## License

[MIT](LICENSE)
