# 泛化调用结果与 Java 异常展示

本改动对应 apache/dubbo-go#3742 的“展示 typed result 与 Java GenericException”。复用现有 `POST /api/v1/service/generic/invoke`，保留请求模型、RPC 调用和原始结果。

## 成功响应

在现有 `data.elapsedMs`、`data.rawResult` 上追加：

| 字段 | 含义 |
| --- | --- |
| resultKind | `typed` 表示 SDK 已返回具体结构体或结构体数组/切片，或已有 IDL 路径完成 protobuf 解码；其他泛化返回值标记为 `generic` |
| targetType | 已选方法 metadata 声明的返回类型；可用时展示，与 resultKind 分开判断 |

日期（含 SQL Time）、BigInteger、BigDecimal 等 Hessian 标量包装类型及其数组/切片仍标记为 `generic`。分类发生在现有 JSON normalization 之前，不把带有返回类型声明的 Map 自动当作 typed result。nil、空集合和原始 JSON 值沿用既有处理。

本次收缩为展示 SDK 已有结果，不增加 typedResult 请求开关，不根据 metadata 动态生成 Go 类型，也不额外调用 InvokeWithType。主动选择目标类型并进行 typed realization 属于后续独立能力，不能把本次的类型展示当作该能力已经实现。

## 失败响应

保留 HTTP 200 及 `code/message/data` envelope。RPC 失败保留原 InternalError code，追加稳定的 `errorType`。Java 业务异常独立提供 class 和 message，例如：

```json
{
  "code": "InternalError",
  "message": "generic invoke failed, please check server logs",
  "data": null,
  "errorType": "business_exception",
  "exceptionClass": "com.example.UserNotFoundException",
  "exceptionMessage": "用户不存在"
}
```

| errorType | 判定依据 |
| --- | --- |
| business_exception | errors.As 匹配 SDK GenericException（兼容指针和值） |
| timeout | context deadline、gRPC DeadlineExceeded、net.Error.Timeout |
| canceled | context cancellation 或 gRPC Canceled |
| serialization_error | 可确认的 json.SyntaxError 或 json.UnmarshalTypeError |
| validation_error | 既有请求、参数类型、数量和签名校验；包含无效 JSON |
| rpc_error | 没有可靠结构化类别的其他 RPC 错误 |

保持原始错误链与底层日志；Cause 不输出到 HTTP。旧 SDK 的不透明 transport 错误只在实际调用上下文已超时/取消时补充对应上下文标记，不按错误文本猜测类别。IDL 的 reflection/unary RPC 错误也追加相同的 errorType，非业务异常优先保留既有 bizerror 的 code/message（包括失败阶段）；IDL 本地校验仍沿用既有处理。业务异常的 envelope message 固定为通用提示，详情仅放在 exceptionClass/exceptionMessage；空 exceptionMessage 保留为空字符串，页面显示“（无异常消息）”。

请求 JSON 解析或字段绑定失败时，保留原 `InvalidArgument`、实际绑定错误 message 和 `data: null`，仅追加 `errorType: validation_error`；不添加推测的 field/expected/actual。

## 依赖兼容

Admin 当前固定的 SDK 版本没有 `filter/generic.GenericException` 公共入口，因此使用 `type GenericException = dubbohessian.GenericException` 复用实际 codec 的公共类型，不复制 Hessian 异常结构。升级到提供新公共入口的 SDK 时需要同步迁移 alias 并运行回归测试。本改动不升级依赖。

## 验证

后端：

```sh
go test -race -p 2 ./pkg/console/model ./pkg/console/service ./pkg/console/handler
```

前端在 `ui-vue3` 下执行（避免 npm build 自动格式化全仓源码）：

```sh
./node_modules/.bin/vitest run --maxWorkers=2 --minWorkers=1
./node_modules/.bin/vite build
```

全仓 CI 检查需先在仓库根执行 `cp -r ui-vue3/dist/ app/dubbo-ui/`，再执行 `make fmt` 和 `make test`。

本次 `make fmt`、全仓 `make test`、相关后端 race 检查、前端全部 66 项测试及生产构建均通过。

新增回归覆盖日期/大数标量分类、空异常消息与 envelope 脱敏、IDL RPC 错误分类及 HTTP 失败阶段消息、JSON 语法/字段类型绑定错误的原有 envelope。既有测试覆盖结果分类与单次 RPC、异常 class/中文 message、当前 SDK 的 Hessian 编解码往返、错误链、超时/序列化错误分类、HTTP envelope、页面展示与下一次请求清理旧异常。

真实 Java/Go provider 到浏览器的端到端验收未执行；现有 opt-in Java E2E 测试需要外部 provider。不能将进程内 codec 往返视为完整跨语言矩阵。
