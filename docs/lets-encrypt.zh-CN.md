# Let's Encrypt 的使用说明

wecert-k8s 的 `issuer: acme` 使用 Let's Encrypt。以下是它对使用方式有影响的事实，核实时间为 2026 年 12 月。

## Let's Encrypt 没有专门的 Kubernetes 产品

Let's Encrypt 自己不提供 Kubernetes 集成。它的官方文档“ACME Client Implementations”在 Kubernetes 一栏列出了两个第三方客户端：cert-manager 和 KCert。wecert-k8s 基于 cert-manager，这是其中最常用的方案。

## 证书 profile

cert-manager 从 v1.18 起支持在签发器上指定 profile（`acme.profile`）。Let's Encrypt 提供三种 profile：

| profile | 有效期 | 最多域名数 | 是否含 Common Name | 说明 |
|---|---|---|---|---|
| `classic`（默认） | 90 天 | 100 | 是 | 不指定 profile 时使用。 |
| `tlsserver` | 45 天 | 25 | 否 | 适合自动化完善的用户。 |
| `shortlived` | 160 小时 | 25 | 否 | 需要完全可靠的自动续期。 |

使用 `tlsserver` 或 `shortlived` 时，控制器会拒绝域名数超过 25 的请求，并报告 `TooManyNamesForProfile`。

这两种 profile 签发的证书不含 Common Name。浏览器和现代 TLS 库只校验 SAN，不受影响；依赖 CN 的旧系统需要先修改。

## 客户端证书只能由私有 CA 签发

带客户端认证 EKU 的 `tlsclient` profile 已于 2026-07-08 停用。Let's Encrypt 不再签发客户端证书。

因此 `issuer: acme` 配合 `usages: ["client auth"]` 会被 CRD 和控制器拒绝。客户端证书（例如 mTLS）请使用 `issuer: private`。

## 有效期会持续缩短

CA/B Forum 要求证书的有效期自 2027-03-15 起不超过 100 天，自 2029-03-15 起不超过 47 天。Let's Encrypt 的 `classic` profile 也可能在此之前缩短有效期。

所以 `issuer: acme` 不设置 `duration` 和 `renewBefore`。cert-manager 按证书的实际有效期续期，默认在有效期过去三分之二时续期。写死的续期时间（例如固定提前 30 天）在短有效期证书上会导致频繁续期，甚至无限续期。

## 续期信息（ARI）

Let's Encrypt 建议客户端按 CA 建议的续期窗口续期，也就是 ARI（RFC 9773）。按 ARI 续期的证书不受 Let's Encrypt 速率限制的约束。

cert-manager 从 v1.21.0 起支持 ARI，但它是默认关闭的实验特性。开启方法是在安装 cert-manager 时加上 `config.featureGates.ACMEUseARI=true`：

```bash
make install-cert-manager ENABLE_ARI=1
```

注意：

- v1.21.3 之前的版本在开启 ARI 后可能出现重复续期，直到触发速率限制。开启 ARI 必须使用 v1.21.3 或更高版本。
- 建议先在测试环境确认续期正常，再在生产集群开启。

## 速率限制与测试环境

整个集群共用一个 Let's Encrypt 账号，所有 `DomainCertificate` 消耗同一份速率限制。配置错误导致的反复重试会很快用完配额。

因此 chart 中的 `acme.server` 默认指向测试环境（staging）。它的速率限制宽松得多，但签发的证书不被浏览器信任。整条链路验证通过后，再切换到生产环境。
