# 在 TKE 上使用 wecert-k8s

本文记录在腾讯云 TKE 上使用时需要注意的地方。

## 安装 DNSPod 的 ACME webhook

cert-manager 没有内置 DNSPod 支持，通配符域名必须通过 DNS-01 验证。腾讯云的官方做法是安装 `cert-manager-webhook-dnspod` webhook。

1. 创建腾讯云 API 密钥，并授予 DNSPod 的记录读写权限。最小权限策略见 [`examples/cam-policy-dnspod.json`](../examples/cam-policy-dnspod.json)。

2. 在 TKE 应用市场中搜索 `cert-manager-webhook-dnspod`，安装到 cert-manager 所在的命名空间（默认是 `cert-manager`）。

3. 创建保存密钥的 Secret：

   ```bash
   kubectl create secret generic dnspod-secret -n cert-manager \
     --from-literal=secretId=<SecretId> \
     --from-literal=secretKey=<SecretKey>
   ```

chart 默认的 `acme.solvers` 按照上面的名称配置：`groupName` 是 `acme.dnspod.com`，`solverName` 是 `dnspod`，密钥 Secret 是 `dnspod-secret`。如果安装的 webhook 使用了不同的名称，或者使用 DNSPod 自己的 Token 而不是腾讯云 API 密钥，请按 webhook 的文档修改 `acme.solvers`。

## 默认使用 DNS-01，而不是 HTTP-01

TKE 默认的 IngressClass 是 `qcloud`，这是腾讯云的 CLB 型 Ingress。cert-manager 做 HTTP-01 验证时会创建一个临时的 Ingress，把它指向验证服务。这种临时 Ingress 能否在 CLB 型 Ingress 上正确路由，目前没有验证，所以 chart 默认使用 DNS-01。

如果集群里运行的是 ingress-nginx 等控制器，并且域名的 80 端口可以被公网访问，可以把 `acme.solvers` 改为 HTTP-01：

```yaml
acme:
  solvers:
    - http01:
        ingress:
          ingressClassName: nginx
```

注意：通配符域名只能使用 DNS-01。另外，cert-manager 从 v1.18 起，ACME 验证路径使用 `PathType: Exact`。如果 ingress-nginx 版本较旧导致验证失败，可以按 cert-manager 的文档关闭 `ACMEHTTP01IngressPathTypeExact` 特性开关作为临时规避。

## Secret 中的证书不会用到 CLB 上

TKE 的 `qcloud` Ingress 由 CLB 终结 TLS，它不读取 Secret 中的证书。`wecert-k8s` 签发的证书供挂载 Secret 的工作负载、Service Mesh 或 Gateway API 使用。

如果要通过 CLB 对外提供 HTTPS，仍然需要把证书上传到腾讯云 SSL。这是 [wecert](https://github.com/susunola/wecert) 负责的场景。

## Private DNS 的 zone 要与 DNSPod 一致

如果 VPC 关联了私有 DNS（Private DNS），并且私有 DNS 中也配置了待签发的域名，那么私有 DNS 中的 zone 必须与 DNSPod 中的一致。否则 cert-manager 查询到的权威 DNS 服务器不正确，DNS-01 验证会一直失败。

## 镜像拉取

控制器镜像默认来自 `ghcr.io`。TKE 节点拉取较慢时，可以把镜像同步到腾讯云的容器镜像服务 TCR，再把 `image.repository` 改为 TCR 的地址。

## 最小的验收步骤

```bash
# 1. cert-manager
make install-cert-manager

# 2. 安装 DNSPod webhook 并创建 Secret（见上文）

# 3. 本 chart
cat > values.yaml <<'EOF'
acme:
  email: ops@example.com
EOF
make install VALUES_FILE=values.yaml
kubectl get clusterissuer

# 4. 用私有 CA 签发一张证书，并用集群内的测试服务检查
kubectl apply -f - <<'EOF'
apiVersion: wecert.io/v1alpha1
kind: DomainCertificate
metadata:
  name: demo
  namespace: default
spec:
  dnsNames: ["demo.internal.example.com"]
  issuer: private
EOF
kubectl get domaincertificate demo -n default --watch
```

`READY` 变为 `True` 后，把 `examples/nginx-tls-test.yaml` 中的 `secretName` 改为 `demo-tls` 并应用，然后从集群内访问。输出中的 `subject`、`issuer` 和 `expire date` 三行就是服务返回的证书：

```bash
kubectl run curl --rm -it --image=curlimages/curl --restart=Never -- \
  curl -skvo /dev/null https://tls-test.default.svc
```
