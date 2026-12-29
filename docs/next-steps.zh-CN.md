# 需要你来完成的事项

这份清单记录 wecert-k8s 部署完成后，需要你来完成的环境准备和对接工作。按顺序进行，每一项都写明了要做什么、怎么确认已经完成。

当前状态：集群上运行的是 wecert-k8s v0.2.1，Console 已开启，ACME 签发器处于关闭状态。

## 1. 确认腾讯云 Prometheus 的采集和告警

chart 已经创建了 ServiceMonitor 和 PrometheusRule。它们是否生效，取决于腾讯云 Prometheus 实例的配置。请在控制台确认以下几项：

1. Prometheus 实例已经关联集群 `cls-fxxlwwag`。
2. 在实例的自定义监控中，能看到下面两个 ServiceMonitor，并且采集目标处于正常状态：
   - `wecert-k8s`，位于 `wecert-system` 命名空间，采集 wecert-k8s 控制器的指标。
   - `wecert-k8s-cert-manager`，位于 `cert-manager` 命名空间，采集 cert-manager 的指标。
3. 在实例的告警规则中，规则组 `wecert-k8s` 包含 8 条规则。
4. 为这个实例配置通知渠道。没有配置通知渠道时，规则会评估，但没有人会收到告警。

如果实例按标签来选择 ServiceMonitor 和 PrometheusRule，在 values 中加上实例要求的标签后重新安装。例如实例要求 `prometheus` 标签：

```yaml
metrics:
  serviceMonitor:
    labels:
      prometheus: <实例 ID>
prometheusRule:
  labels:
    prometheus: <实例 ID>
```

**确认方法**：在实例的查询界面中执行下面的查询，能查到一条记录就说明采集已经生效。

```text
wecert_k8s_build_info
```

采集生效之前，`WecertK8sControllerAbsent` 告警会处于触发状态。这是正常的，采集生效后它会消失。

## 2. 打开 Console

Console 通过端口转发访问。先登录跳转机 `43.134.24.205`，然后执行：

```bash
kubectl port-forward -n wecert-system svc/wecert-k8s-console 8082:8082
```

在浏览器中打开 `http://127.0.0.1:8082/console`，输入 token。

token 保存在跳转机的 `/root/work/wecert-k8s-values.yaml` 文件中，对应 `console.token`。如果跳转机与本机之间没有图形界面，可以在本机执行端口转发，或者使用 SSH 隧道。

**确认方法**：输入 token 后，页面上显示两个签发器的状态。其中私有 CA 处于就绪状态；ACME 签发器显示未就绪，这是正常的，因为它目前处于关闭状态。

## 3. 准备 ACME 链路的验收材料

ACME 签发器用于从 Let's Encrypt 签发公网证书，目前处于关闭状态。验收这条链路需要你准备：

1. **一个域名**：托管在 DNSPod 上，用来签发通配符证书，例如 `example.com` 和 `*.example.com`。
2. **腾讯云 API 密钥**：具有 DNSPod 的记录读写权限。最小权限策略见 `examples/cam-policy-dnspod.json`。建议由你自己创建 Secret，避免在对话中传递密钥。在跳转机上执行，把尖括号中的内容替换成实际值：

   ```bash
   kubectl create secret generic dnspod-secret -n cert-manager \
     --from-literal=secretId=<SecretId> \
     --from-literal=secretKey=<SecretKey>
   ```

3. **联系邮箱**：Let's Encrypt 用它在证书即将过期时发送提醒。
4. **选择 webhook 的安装方式**：Let's Encrypt 验证域名时需要 `cert-manager-webhook-dnspod`。有两种安装方式，选择一种即可：
   - 在 TKE 的应用市场中搜索 `cert-manager-webhook-dnspod`，安装到 `cert-manager` 命名空间。
   - 由我用 Helm 安装社区的 chart。

准备好之后，把域名、邮箱和安装方式告诉我。我会安装 webhook，在 values 中填写邮箱并开启 ACME，然后用通配符证书完成验收。

## 4. 可选事项

- **日志的长期保存**：在日志服务 CLS 中为集群开启容器日志采集，并把 `wecert-system` 命名空间加入采集范围。
- **避免重复采集**：如果 Prometheus 实例已经采集了 cert-manager 的指标，在 values 中设置 `metrics.certManagerServiceMonitor.enabled: false`。
- **更详细的日志**：排查问题时，可以在 values 中增加启动参数：

  ```yaml
  extraArgs:
    - --zap-log-level=debug
  ```

## 相关文档

- [监控、告警和日志的说明](../README.zh-CN.md#监控与告警)
- [在 TKE 上对接监控、告警和日志](observability.zh-CN.md)
- [在 TKE 上使用 wecert-k8s](tke.zh-CN.md)
- [Let's Encrypt 的使用说明](lets-encrypt.zh-CN.md)
