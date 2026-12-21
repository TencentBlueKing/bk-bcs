# BCS Ingress Controller

BCS Ingress Controller 通过 Kubernetes 自定义资源管理云负载均衡器的监听器和后端，并为工作负载分配端口。

## PortPool 端口分配

- 一个 PortPool 可以包含多个 item。每个 item 指定目标负载均衡器和可分配的端口范围。
- `startPort` 和 `endPort` 的取值范围为 1–65535，且 `endPort` 必须大于 `startPort`。控制器按 `[startPort, endPort)` 分配端口。`segmentLength` 省略或为 0 时按 1 处理。
- 在支持双协议分配的端口池中，Pod 通过 `TCP_UDP` 申请端口时，同一端口或端口段的 TCP 和 UDP 都必须可分配。
