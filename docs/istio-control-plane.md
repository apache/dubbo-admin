# 使用原版 Istio 管理 Dubbo Triple 服务

Admin 提供单集群配置预览。独立的 `dubbo-controller` 读取跨网关服务导出配置和提供侧实例，为提供侧与消费侧分别创建标准 Istio 资源。两个程序使用仓库根目录的 Go 模块。Istiod 和网关使用官方发行版，由集群管理员安装。

## 单集群规则预览

登录后调用 `POST /api/v1/control-plane/istio/preview`，请求体为 `{"binding": ...}`。见 [Kubernetes 示例](examples/istio-kubernetes-binding.json) 和 [Nacos 示例](examples/istio-nacos-binding.json)。

- `source.type` 指定实例来源，`dataPlane` 指定治理方式。预览支持 `native-xds`。传统 Dubbo 客户端仍通过现有 governor 发布规则。
- 两种来源都生成当前命名空间可见的 DestinationRule 和 VirtualService，可配置子集权重、超时和最大并发请求数。字段能生成资源并不保证所有 SDK 都会执行该字段。
- Kubernetes 来源复用 Istiod 发现的 Service 和 EndpointSlice，要求绑定名称和 Service 名称相同。Admin 不修改原生 Service。
- Nacos 来源使用请求里的实例快照生成 ServiceEntry，忽略未就绪实例。就绪实例需要声明 `security.istio.io/tlsMode=istio`。标签不能替代实际的 mTLS 配置。请核实 `serverIdentities` 对应实际提供者的 SPIFFE 服务账号身份。
- 响应的 `data.hostname` 是服务域名，`data.plans` 列出目标集群和资源。此接口只做预览，无注册中心读取、绑定持久化或资源发布操作。

## 跨网关服务导出

一次运行读取一个方向的一份 [JSON 配置](examples/istio-gateway-export.json)。使用前将示例地址、标签、账号和服务名替换为实际值。示例中的两个命名空间同名，部署在不同集群。

1. 提供侧和消费侧需安装支持 `networking.istio.io/v1` 的 Istio。配置可互信的工作负载证书和 `cluster.local` 信任域。部署提供侧网关工作负载及其 Service，使用 `gatewaySelector` 选中网关，确保消费侧能访问 `gatewayIP:gatewayPort`。Controller 管理的是 Gateway 配置，不创建负载均衡器。
2. `podSelector` 和 `serviceAccount` 限定提供侧应用。服务使用 Triple 原生 mTLS，业务和 MetadataService V1 共享 `workloadPort`。请在提供侧配置相应的认证和授权策略。
3. 至少设置 `kubernetesService` 和 `nacos` 之一。仅使用 Kubernetes 时删除整个 `nacos` 字段。仅使用 Nacos 时删除 `kubernetesService`。两者均设置时按 Pod UID 合并去重，任一来源仍包含该 Pod 时它仍可入选。Nacos 使用 SDK 的默认 gRPC 端口偏移，认证信息通过 `NACOS_USERNAME` 和 `NACOS_PASSWORD` 环境变量提供。
4. 消费侧使用支持实例级 SNI 和网关端口映射的 Dubbo SDK。引用目标为 `<name>.<providerNamespace>.dubbo.mesh` 和 `servicePort`。当前 SDK 适配需要在启动时显式指定导入目标。示例对应的 JVM 参数如下。

```text
-Ddubbo.xds.gateway.host=orders.apps.dubbo.mesh
-Ddubbo.xds.gateway.address=192.0.2.10:15443
-Ddubbo.xds.gateway.identity=spiffe://cluster.local/ns/apps/sa/orders
```

### 构建和预览

从仓库根目录执行以下命令。可用 `in-cluster` 替代某一侧的 kubeconfig 路径，以使用当前 Pod 的服务账号。预览只需要提供侧的 Pod 列表权限。启用 Kubernetes 服务来源时还需要 EndpointSlice 列表权限。

```sh
go build -o bin/dubbo-controller ./app/dubbo-controller
bin/dubbo-controller -config docs/examples/istio-gateway-export.json \
  -provider-kubeconfig "$PROVIDER_KUBECONFIG"
```

默认执行一次，输出 `provider` 和 `consumer` 两组资源。提供侧包含真实 Pod 地址，仅限有权访问提供侧信息的人员查看。消费侧只收到网关入口、路由标识、权重及服务身份。

### 发布和周期同步

在两个目标命名空间为 Controller 授予 Gateway、VirtualService、DestinationRule、ServiceEntry 的 get、list、create、update、delete 权限。为每条导出关系选择唯一且稳定的 `id`，同一个绑定只运行一个写入进程。以下命令会创建、更新和清理两侧受管资源。

```sh
bin/dubbo-controller -config docs/examples/istio-gateway-export.json \
  -provider-kubeconfig "$PROVIDER_KUBECONFIG" \
  -consumer-kubeconfig "$CONSUMER_KUBECONFIG" \
  -apply -interval 15s
```

省略 `-interval` 时只执行一次。定期同步每轮重新取实例和资源状态，配置文件在进程启动时读取。运行进程需能访问两个 Kubernetes API 和所配置的 Nacos 服务。网络、读权限或身份校验失败时本轮不发布，写入中断时下一轮按现状重试。两侧写入不具备跨集群事务性。

资源通过 `app.kubernetes.io/managed-by=dubbo-controller`、`dubbo.apache.org/export=<id>` 和 `dubbo.apache.org/side=provider|consumer` 标记归属。遇到同名且不属于该绑定的对象时停止本轮发布。已确认无可用实例时，清空消费侧 ServiceEntry 的端点，撤下路由并清理旧的实例资源。停止进程会保留已发布资源。变更目标命名空间或绑定 ID 前需另行核查和清理原绑定的资源。

当前按实例均分整数百分比，单个导出最多支持 100 个实例。只匹配运行中、就绪、非 hostNetwork 的 Pod 主 IP 和指定端口。Kubernetes 来源核对 EndpointSlice 的 Pod 引用和 UID，Nacos 来源按 IP 关联当前 Pod 并检查健康、启用状态和正权重。Nacos 自身不提供该 Pod 的 UID。不同来源需要独立摘除时，使用不重叠的成员集合。

更多网关互操作验证步骤见 [集成测试说明](../test/istio-gateway/README.md)。
