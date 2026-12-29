# wecert-k8s

**简体中文** | [English](README.md)

在 Kubernetes 中为域名自动签发和管理证书。证书由 [cert-manager](https://cert-manager.io) 签发和续期，保存在 `kubernetes.io/tls` Secret 中，供挂载 Secret 的工作负载、Service Mesh 或 Gateway API 使用。

| `spec.issuer` | 来源 | 适用场景 |
|---|---|---|
| `private` | 集群自带的私有 CA | 内网域名、客户端证书（mTLS）。浏览器默认不信任，需要分发根证书。 |
| `acme` | Let's Encrypt（DNS-01 验证） | 公网域名，包括通配符。证书被浏览器信任。 |

## 工作原理

创建一个 `DomainCertificate`：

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

1. 控制器把它转换成同一命名空间下的 cert-manager `Certificate`。
2. cert-manager 向签发器申请证书，写入 Secret（上例中是 `example-com-tls`），并在到期前自动续期。
3. 控制器把 cert-manager 的状态写回 `DomainCertificate` 的 `status`。

修改 `spec`（例如增减域名）会自动重新签发。删除 `DomainCertificate` 会连带删除 `Certificate` 和它的 Secret。

## 安装

前提条件：

- Kubernetes 1.32 及以上。这是 cert-manager 1.20 及以上的要求。
- Helm 3 或 4。
- 使用 `issuer: acme` 时，域名托管在 DNSPod，并有 DNSPod 记录读写权限的腾讯云 API 密钥。

安装顺序：

1. 安装 cert-manager。cert-manager 官方要求它单独安装，不能作为子 chart 嵌入。

   ```bash
   make install-cert-manager        # 默认版本 v1.21.4
   ```

2. 安装 DNSPod 的 ACME webhook，并创建保存 API 密钥的 Secret。步骤见 [docs/tke.zh-CN.md](docs/tke.zh-CN.md)。

3. 安装本 chart。

   ```bash
   cat > values.yaml <<'EOF'
   acme:
     email: ops@example.com      # 必填，Let's Encrypt 用它发送到期提醒
   EOF
   make install VALUES_FILE=values.yaml
   ```

   镜像默认是 `ghcr.io/jerryz529/wecert-k8s`。集群拉取慢时，把 `image.repository` 改成国内镜像地址。

4. 等签发器就绪：

   ```bash
   kubectl get clusterissuer
   ```

ACME 签发器默认指向 Let's Encrypt 的测试环境（staging），它签发的证书不被浏览器信任。整条链路验证通过后，把 `acme.server` 改为 `https://acme-v02.api.letsencrypt.org/directory` 并重新执行 `make install`。

## 使用

```bash
kubectl apply -f examples/acme-wildcard.yaml
kubectl get domaincertificates -A
```

```text
NAMESPACE   NAME         READY   SECRET             ISSUER   NOT AFTER
prod        example-com  True    example-com-tls    acme     2027-03-28T...
```

签发完成后，Secret 包含 `tls.crt`、`tls.key` 和 `ca.crt`：

```bash
kubectl get secret example-com-tls -n prod
```

使用私有 CA 的证书时，客户端需要信任根证书。导出根证书并分发到客户端：

```bash
kubectl get secret wecert-root-ca -n cert-manager \
  -o jsonpath='{.data.ca\.crt}' | base64 -d > ca.crt
```

在不经过 ingress 的情况下检查 Secret 是否正确，可以用 `examples/nginx-tls-test.yaml` 中的测试服务。

## 字段参考

### `spec`

| 字段 | 必填 | 说明 |
|---|---|---|
| `dnsNames` | 是 | 证书覆盖的域名。通配符只能位于最左侧，例如 `*.example.com`。 |
| `issuer` | 是 | `private` 或 `acme`。 |
| `secretName` | 否 | 保存证书的 Secret。默认 `<名称>-tls`。 |
| `commonName` | 否 | 证书的 CN，最多 64 个字符。TLS 客户端校验的是 `dnsNames`。 |
| `duration` | 否 | 证书有效期，例如 `2160h`。仅 `issuer: private` 有效。 |
| `renewBefore` | 否 | 提前多久续期，例如 `720h`。仅 `issuer: private` 有效。 |
| `usages` | 否 | 证书用途。不填时为 TLS 服务器证书；客户端证书填 `["client auth"]`，此时 `issuer` 必须是 `private`。 |
| `privateKey` | 否 | `algorithm`（`ECDSA` 或 `RSA`）和 `size`。默认 ECDSA 256。 |

`issuer: acme` 不设置有效期和续期时间：证书的有效期由 Let's Encrypt 决定，cert-manager 在有效期过去三分之二时续期。

### `status`

| 字段 | 说明 |
|---|---|
| `conditions` | `Ready` 条件，`True` 表示证书已签发并写入 Secret。 |
| `notAfter`、`renewalTime`、`lastFailureTime` | 证书的到期时间、计划续期时间和最近一次失败时间。 |
| `secretName`、`issuerRef` | 保存证书的 Secret 和签发它的 ClusterIssuer。 |

`Ready` 为 `False` 时的原因：

| 原因 | 含义与处理 |
|---|---|
| `Issuing` | cert-manager 正在签发，等待即可。 |
| `CertificateNotReady` | cert-manager 报告签发失败。执行 `kubectl describe certificate <名称> -n <命名空间>` 查看原因。 |
| `IssuerNotReady` | ClusterIssuer 不存在或尚未就绪。执行 `kubectl describe clusterissuer <名称>`。控制器每 30 秒重试。 |
| `IssuerMismatch` | ClusterIssuer 的类型与 `issuer` 不匹配。检查 chart 中的 `issuerName` 设置。 |
| `WildcardNeedsDNS01` | 域名含通配符，但 ACME 签发器没有配置 DNS-01 solver。 |
| `ClientCertNeedsPrivateCA` | `issuer: acme` 不能签发客户端证书，改用 `issuer: private`。 |
| `TooManyNamesForProfile` | ACME 签发器使用 `tlsserver` 或 `shortlived` profile 时，一张证书最多 25 个域名。 |
| `InvalidKeySpec` | `privateKey` 的算法与位数不匹配。 |
| `CertificateConflict` | 同名 `Certificate` 已存在，但不属于这个 `DomainCertificate`。 |
| `ReconcileError` | 调和过程出错，错误信息见条件详情。控制器会自动重试。 |

## 配置

`values.yaml` 中的主要配置项：

| 配置项 | 默认值 | 说明 |
|---|---|---|
| `image.repository`、`image.tag` | `ghcr.io/jerryz529/wecert-k8s` | 控制器镜像。`tag` 默认为 chart 的 `appVersion`。 |
| `privateCa.enabled` | `true` | 是否创建私有 CA。 |
| `privateCa.issuerName` | `wecert-private-ca` | `issuer: private` 使用的 ClusterIssuer。 |
| `privateCa.commonName`、`duration`、`keyAlgorithm`、`keySize` | `wecert-k8s Root CA`、`87600h`、`ECDSA`、`384` | 根 CA 的属性。根 CA 续期时私钥保持不变。 |
| `acme.enabled` | `true` | 是否创建 ACME 签发器。 |
| `acme.issuerName` | `wecert-acme` | `issuer: acme` 使用的 ClusterIssuer。 |
| `acme.server` | Let's Encrypt staging | ACME 目录地址。 |
| `acme.email` | 无，启用时必填 | 接收到期提醒的邮箱。 |
| `acme.profile` | 空，即 `classic` | Let's Encrypt 的证书 profile，可选 `tlsserver` 或 `shortlived`。详见 [docs/lets-encrypt.zh-CN.md](docs/lets-encrypt.zh-CN.md)。 |
| `acme.solvers` | DNS-01 加 DNSPod webhook | ACME 验证方式。必须与集群中安装的 webhook 匹配。 |
| `certManagerNamespace` | `cert-manager` | cert-manager 所在的命名空间。根 CA 的 Secret 保存在这里。 |
| `metrics.serviceMonitor` | 启用，间隔 30 秒 | 控制器指标的 ServiceMonitor。只有集群中存在 `monitoring.coreos.com` API 时才会创建。`labels` 用于让 Prometheus 实例选中它。 |
| `metrics.certManagerServiceMonitor.enabled` | `true` | 是否同时采集 cert-manager 在 9402 端口暴露的指标。 |
| `prometheusRule` | 启用 | 告警规则，同样只在集群中存在 `monitoring.coreos.com` API 时创建。 |
| `console.enabled`、`console.token` | 关闭 | Console。开启时必须提供至少 16 个字符的 token。 |

## 监控与告警

控制器在容器的 8080 端口暴露 Prometheus 指标，路径是 `/metrics`。

| 指标 | 类型 | 标签 | 含义 |
|---|---|---|---|
| `wecert_k8s_domaincertificate_ready` | Gauge | `namespace`、`name`、`issuer`、`reason` | `Ready` 为 True 时是 1。`reason` 是 `Ready` 条件的原因。 |
| `wecert_k8s_domaincertificate_not_before_timestamp_seconds` | Gauge | `namespace`、`name`、`issuer` | 证书生效时间。尚未签发时不输出。 |
| `wecert_k8s_domaincertificate_not_after_timestamp_seconds` | Gauge | `namespace`、`name`、`issuer` | 证书到期时间。尚未签发时不输出。 |
| `wecert_k8s_domaincertificate_renewal_timestamp_seconds` | Gauge | `namespace`、`name`、`issuer` | cert-manager 计划的续期时间。 |
| `wecert_k8s_issuer_ready` | Gauge | `issuer`、`kind` | ClusterIssuer 是否就绪，`kind` 为 `private` 或 `acme`。签发器不存在时为 0。 |
| `wecert_k8s_build_info` | Gauge | `version` | 控制器的版本，值恒为 1。 |

此外还有 controller-runtime 自带的指标，例如调和错误数 `controller_runtime_reconcile_errors_total` 和调和耗时。

chart 创建了指标 Service 和 ServiceMonitor。在腾讯云 Prometheus 中，需要先把 Prometheus 实例与集群关联，实例才会采集这些指标。告警规则以 PrometheusRule 的形式创建，集群里也有一份独立的规则文件 `deploy/prometheus/wecert-k8s-alerts.yaml`，供不使用 PrometheusRule 的环境使用。

| 告警 | 触发条件 | 持续时间 | 含义与处理 |
|---|---|---|---|
| `WecertK8sDomainCertificateRefused` | 未就绪，原因不是 `Issuing` | 15 分钟 | 请求被拒绝，需要修改 `DomainCertificate` 或签发器。 |
| `WecertK8sDomainCertificateStuckIssuing` | 一直在签发中 | 1 小时 | cert-manager 一直没有签发成功。 |
| `WecertK8sDomainCertificateExpiring` | 剩余有效期小于有效期的四分之一 | 30 分钟 | 证书快到期，还没有续期。 |
| `WecertK8sDomainCertificateRenewalOverdue` | 超过计划续期时间 6 小时 | 30 分钟 | 到了续期时间没有续期。 |
| `WecertK8sDomainCertificateExpired` | 已经过期 | 立即 | 证书已过期，严重级别。 |
| `WecertK8sIssuerNotReady` | 签发器未就绪 | 15 分钟 | ClusterIssuer 不可用或不存在。 |
| `WecertK8sControllerAbsent` | 没有控制器的指标 | 10 分钟 | 控制器没有运行，或者指标没有被采集。严重级别。 |
| `WecertK8sReconcileErrors` | 30 分钟内出现调和错误 | 30 分钟 | 控制器反复出错，查看日志。 |

对接腾讯云 Prometheus 的步骤见 [docs/observability.zh-CN.md](docs/observability.zh-CN.md)。部署完成后需要你来完成的事项，记录在 [docs/next-steps.zh-CN.md](docs/next-steps.zh-CN.md)。

## Console

Console 是控制器内置的一个页面，可以查看和签发证书。它只在集群内提供 Service，用 token 鉴权，通过端口转发访问。

1. 生成一个至少 16 个字符的 token，写入 values：

   ```yaml
   console:
     enabled: true
     token: "<openssl rand -hex 32 生成的值>"
   ```

   拥有 token 的人可以查看集群里所有证书的信息，并创建和删除 `DomainCertificate`。请把 token 当作凭证保管。

2. 执行 `make install`，然后建立端口转发：

   ```bash
   kubectl port-forward -n wecert-system svc/wecert-k8s-console 8082:8082
   ```

3. 在浏览器中打开 `http://127.0.0.1:8082/console`，输入 token。

页面包含以下内容：

- 签发器状态：私有 CA 和 ACME 是否就绪，ACME 的服务地址、profile 和验证方式。
- 证书列表：可以搜索，并按命名空间、签发器和状态筛选。
- 证书详情：状态、域名、Secret 中证书的信息（签发者、有效期、序列号）和事件。页面不读取私钥。
- 创建和删除 `DomainCertificate`，下载根证书。

也可以导出一份离线快照：

```bash
curl -H "Authorization: Bearer $TOKEN" 'http://127.0.0.1:8082/console?snapshot=1' -o console.html
```

接口都需要 token，放在 `Authorization: Bearer <token>` 或 `X-Wecert-Token` 请求头中：

| 方法 | 路径 | 功能 |
|---|---|---|
| GET | `/api/inventory` | 全部证书和签发器的状态。 |
| GET | `/api/domaincertificates/{namespace}/{name}` | 一个证书的详情。 |
| POST | `/api/domaincertificates` | 创建 `DomainCertificate`。 |
| DELETE | `/api/domaincertificates/{namespace}/{name}` | 删除 `DomainCertificate`。 |
| GET | `/api/root-ca` | 私有根证书（PEM 格式）。 |

## 日志

控制器把日志以 JSON 格式写到标准输出，字段包括时间、级别、消息，以及 `domaincertificate`、`namespace`、`issuer` 这类标识字段。

以下情况会写一条日志：

- 创建或更新 cert-manager 的 `Certificate`，以及删除时清理 `Certificate` 和 Secret。
- `Ready` 条件的状态或原因发生变化，日志里有旧原因、新原因和消息。同一状态持续时不重复记录。
- 调和出错。
- Console 的每个请求，记录方法、路径、状态码和耗时。日志中不会出现 token。

排查问题时，提高日志级别可以看到每轮调和的细节：

```bash
# 在 values 中为控制器增加启动参数，然后重新安装
extraArgs:
  - --zap-log-level=debug
```

或者临时查看某个 Pod 的日志：

```bash
kubectl logs -n wecert-system deploy/wecert-k8s --since=1h | grep status
```

在 TKE 上，容器标准输出可以由日志服务 CLS 采集。在控制台为集群开启日志采集，并把 `wecert-system` 命名空间加入采集范围后，就可以按 JSON 字段检索。

## 权限说明

- 控制器只操作自己拥有的 `Certificate`。如果同名的 `Certificate` 已存在且不属于这个 `DomainCertificate`，控制器不会修改它，并报告 `CertificateConflict`。
- 删除 `DomainCertificate` 时，cert-manager 不会删除它写入的 Secret，所以由控制器删除。控制器只删除带有 cert-manager 标记、确属这个 `DomainCertificate` 的 Secret，同名的其他 Secret 不受影响。
- Console 使用控制器的服务账号工作：读取 Secret 中的证书和事件，并创建和删除 `DomainCertificate`。它不读取私钥。
- 整个集群共用一个 Let's Encrypt 账号。任何能创建 `DomainCertificate` 的命名空间都会消耗同一份速率配额。请用 RBAC 控制谁能创建这个资源。
- 关于 TKE 的注意事项（CLB 型 Ingress、私有 DNS）见 [docs/tke.zh-CN.md](docs/tke.zh-CN.md)。

## 与 wecert 的关系

[wecert](https://github.com/susunola/wecert) 面向“TLS 在腾讯云 CLB 终结”的场景，把证书上传到腾讯云 SSL 并换绑 CLB 监听器。`wecert-k8s` 面向“TLS 在集群内终结”的场景，把证书写入 Secret。两者可以同时使用。

## 开发

```bash
make help            # 列出全部目标
make build           # 编译到 bin/manager
make test            # 单元测试
make manifests       # 生成 CRD、deepcopy 代码，并把 CRD 复制进 chart
make helm-lint       # 检查并渲染 chart
make alerts          # 从 chart 的 PrometheusRule 模板生成独立的告警规则文件
make test-envtest    # 集成测试，需要先设置 KUBEBUILDER_ASSETS
```

修改 `api/v1alpha1` 后要重新执行 `make manifests` 并提交生成的文件。修改告警规则时只改 chart 里的 `templates/prometheusrule.yaml`，然后执行 `make alerts` 并提交生成的文件。

## 许可证

[MIT](LICENSE)
