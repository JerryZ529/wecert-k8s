# 在 TKE 上对接监控、告警和日志

本文说明如何在 TKE 上采集 wecert-k8s 的指标、让告警规则生效，以及如何收集日志。指标和告警的含义见 [README](../README.zh-CN.md#监控与告警)。

## 1. 整体结构

```text
wecert-k8s 控制器
  ├─ :8080/metrics   wecert_k8s_* 指标和 controller-runtime 指标
  └─ 标准输出         JSON 日志
        │
        ├─ Service ──> ServiceMonitor ──> 腾讯云 Prometheus 实例（采集、存储、评估告警规则）
        │                                      └─> 通知渠道
        └─ 容器日志采集 ──> 日志服务 CLS

cert-manager
  └─ :9402/metrics ──> ServiceMonitor ──> 同一个 Prometheus 实例
```

wecert-k8s 的 chart 创建 Service、ServiceMonitor 和 PrometheusRule。采集、存储、告警评估和通知都由腾讯云 Prometheus 负责，wecert-k8s 自身不保存指标，也不发送告警。

## 2. 前提条件

- 集群中已经安装腾讯云 Prometheus 的自定义资源：`servicemonitors.monitoring.coreos.com` 和 `prometheusrules.monitoring.coreos.com`。可以用下面的命令确认：

  ```bash
  kubectl get crd | grep monitoring.coreos.com
  ```

  没有这两个资源时，chart 不会创建 ServiceMonitor 和 PrometheusRule，安装不会失败，但也不会被采集。

- 已经创建腾讯云 Prometheus 实例，并把它与这个集群关联。这一步在腾讯云控制台完成。

## 3. 对接步骤

### 3.1 安装或升级 chart

ServiceMonitor 和 PrometheusRule 默认开启：

```bash
make install VALUES_FILE=values.yaml
```

### 3.2 确认资源已经创建

```bash
kubectl get svc,servicemonitor,prometheusrule -n wecert-system
kubectl get servicemonitor -n cert-manager
```

应该看到：

- `wecert-k8s-metrics` Service 和 `wecert-k8s` ServiceMonitor，在 `wecert-system` 命名空间。
- `wecert-k8s` PrometheusRule，在 `wecert-system` 命名空间。
- `wecert-k8s-cert-manager` ServiceMonitor，在 cert-manager 的命名空间。

### 3.3 让 Prometheus 实例采集指标

在腾讯云 Prometheus 实例的控制台中确认两件事：

1. 实例已关联这个集群。
2. 实例的自定义监控中出现了 `wecert-system` 命名空间下的 `wecert-k8s` ServiceMonitor，采集目标处于正常状态。

如果实例按标签选择 ServiceMonitor，在 values 中加上它要求的标签后重新安装。例如实例要求 `prometheus` 标签：

```yaml
metrics:
  serviceMonitor:
    labels:
      prometheus: <实例 ID>
prometheusRule:
  labels:
    prometheus: <实例 ID>
```

### 3.4 确认指标已经入库

在实例的查询界面中执行：

```text
wecert_k8s_build_info
```

能查到一条记录，说明采集已经生效。然后查询：

```text
wecert_k8s_domaincertificate_ready
wecert_k8s_issuer_ready
```

每张证书有一条 `wecert_k8s_domaincertificate_ready`，`reason` 标签是它的状态原因。即使集群里还没有证书，`wecert_k8s_issuer_ready` 也应该有两条记录。

### 3.5 确认告警规则生效

在实例的告警规则列表中找到 `wecert-k8s` 规则组，它包含 8 条规则。然后为这个实例配置通知渠道。

在配置通知渠道之前，规则会评估，但不会有人收到告警。

### 3.6 不依赖 Prometheus 检查指标

通过端口转发直接读取指标：

```bash
kubectl port-forward -n wecert-system svc/wecert-k8s-metrics 8080:8080
curl -s localhost:8080/metrics | grep wecert_k8s_
```

## 4. 日志

控制器把 JSON 日志写到标准输出。最简单的查看方式：

```bash
kubectl logs -n wecert-system deploy/wecert-k8s --since=1h
kubectl logs -n wecert-system deploy/wecert-k8s --since=1h | grep '"level":"error"'
```

要让日志长期保存并可检索，在日志服务 CLS 中为这个集群开启容器日志采集，并把 `wecert-system` 命名空间加入采集范围。日志是 JSON 格式，采集后可以按 `domaincertificate`、`namespace`、`reason` 等字段检索。

## 5. 注意事项

- **采集和告警是否生效取决于 Prometheus 实例的配置。** chart 只创建 ServiceMonitor 和 PrometheusRule。实例没有关联集群，或者没有选中这些资源时，指标不会被采集。
- **`WecertK8sControllerAbsent` 在采集未生效时会触发。** 这条规则检测的是控制器的指标是否存在。刚安装完、还没有配置采集时出现这条告警是正常的，配置好采集后它会消失。
- **cert-manager 的指标也在采集范围内。** Prometheus 实例如果已经采集了 cert-manager 的指标，会出现重复的采集目标。在 values 中设置 `metrics.certManagerServiceMonitor.enabled: false` 可以关闭。
- **告警规则只在 PrometheusRule 中评估。** 使用独立的规则文件 `deploy/prometheus/wecert-k8s-alerts.yaml` 时，需要自行加载到 Prometheus。
