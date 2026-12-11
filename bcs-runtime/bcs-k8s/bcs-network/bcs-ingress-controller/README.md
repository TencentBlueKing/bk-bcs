# BCS Ingress Controller

## 阿里云 NLB MR1 支持范围

- Ingress 需显式指定一个 `nlb-` 开头的负载均衡器 ID，支持 `<region>:<nlb-id>` 写法。MR1 不支持按名称查找负载均衡器或使用 ALB。
- Ingress 静态规则和工作负载端口映射支持四层 TCP、UDP。MR1 不支持七层路由、`TCP_SSL`、证书、SNI、非零监听器优先级、自定义健康检查或蓝鲸拨测。蓝鲸拨测由 `uptimeCheck.enabled` 控制。TCP 后端组使用 NLB 默认健康检查，UDP 后端组配置 UDP 健康检查。

### PortPool 分配边界

- 每个 PortPool item 只允许声明一个 NLB ID。同一个 PortPool 可以包含多个 item。
- item 的 `protocol` 支持 `TCP`、`UDP` 或 `TCP,UDP`，省略时使用 TCP 和 UDP。Pod 通过 `TCP_UDP` 申请双协议端口时，同一个端口或端口段的 TCP 和 UDP 槽位都必须就绪且未占用。
- 端口范围是 `[startPort, endPort)`，`endPort` 不参与分配。两个端口字段受 PortPool CRD 的 1–65535 限制，且 `endPort` 必须大于 `startPort`。`segmentLength` 省略或为 0 时按 1 处理，大于 1 时必须整除端口范围宽度。每个 item 的端口范围宽度乘以协议数最多为 4000。
- 对 Pod 使用 HostPort 的端口段，Pod 必须在同一容器内声明同协议的连续容器端口及连续 HostPort，顺序对应。
- 控制器仅分配对应 Listener 已同步的槽位。单个 Listener 未就绪只影响其槽位。读取任一目标负载均衡器的 Listener 列表失败时，整个 item 暂停分配，直至控制器重新确认各槽位状态。
