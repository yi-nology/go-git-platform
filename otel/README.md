# go-git-platform OTel adapter

可选的 OpenTelemetry 适配层，把 [`transport/metrics`](../transport/metrics) 的
`Recorder` 观测面接到 OTel meter。**独立 Go module**：根 SDK
（`github.com/yi-nology/go-git-platform`）不引入任何 OTel 依赖，不消费
OpenTelemetry 的调用方零感知。

```
github.com/yi-nology/go-git-platform/otel
```

## 安装

```sh
go get github.com/yi-nology/go-git-platform/otel@latest
```

模块版本线为 `otel/vX.Y.Z`；当前 `go.mod` 钉住一个已发布的根 SDK 版本
（见文件内 require）。

## 接线

```go
import (
    sdkmetric "go.opentelemetry.io/otel/sdk/metric"

    gpprovider "github.com/yi-nology/go-git-platform/provider"
    ggpotel "github.com/yi-nology/go-git-platform/otel"
)

mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
rec, err := ggpotel.NewRecorder(mp.Meter("go-git-platform"))
if err != nil {
    return err
}

cfg := gpprovider.Config{
    Platform: model.PlatformGitHub,
    Token:    token,
    Hooks: &gpprovider.Hooks{
        Response: []gpprovider.ResponseHook{rec.Hook()},
    },
}
```

`rec.Hook()` 观测每一次完成的 HTTP 交换——包括被包装的第三方平台 SDK
发出的请求（远端包装器挂在 transport 管线同一点）。

## 指标

| Instrument | 类型 | 单位 | 属性 |
|---|---|---|---|
| `git_platform.http.client.requests` | counter | `{request}` | `http.request.method`、`url.template`、`http.response.status_code`、`http.response.status_class` |
| `git_platform.http.client.duration` | histogram | `s` | `http.request.method`、`url.template` |
| `git_platform.http.client.failures` | counter | `{failure}` | method/path + `error.type` |

- `http.response.status_class` 取值 `1xx`–`5xx`；交换在拿到响应前失败时为
  `error`。
- `error.type` 取值 `canceled` / `timeout` / `network` / `http_4xx` /
  `http_5xx` / `error`。4xx 与 5xx 都计入 failures：认证失败、限流、路径
  漂移同样是运维要看的信号。
- `url.template` 默认走 [`transport/metrics.ClassifyPath`](../transport/metrics)：
  数字段与长 hex 段折叠成 `{id}`，仓库名保留（部署内有界，且通常正是要
  切片的维度）。多租户宿主可传 `otel.WithClassifier` 自定义折叠。

## 与 oekit/tracing 的关系

- `oekit/tracing` 负责 OTel **初始化/导出**（全局 TracerProvider /
  MeterProvider、OTLP、传播器）。用它 `tracing.Init` 之后，把
  `otel.GetMeterProvider().Meter("go-git-platform")` 传给本包的
  `NewRecorder` 即可，本模块不重复初始化（`otel` 是 OTel API 包）。
- 本模块只做 `transport/metrics.Recorder` → OTel meter 的适配：根 SDK 必须
  保持零 OTel 依赖，而 `oekit/tracing/httpotel` 的 `RoundTripper` 封装接不进
  SDK（`provider.Config` 只有 Hooks，没有 Transport 注入点）。
- 上游提案 [oekit/tracing#253](https://github.com/oekit/tracing/issues/253)
  计划提供通用 `hookmetrics` 适配（`Observer` 接口 + 与
  `transport.ResponseHook` 同形的返回值）。落地后本模块与 `otel/vX.Y.Z`
  版本线将删除/迁移到 `oekit/tracing`，下游不再需要独立适配包。

## 版本与依赖纪律

- OTel 四个模块（api / metric / sdk / sdk-metric）按上游要求**同版锁定**。
- 只有本模块的 `go.mod` 出现 OTel；根 SDK 的依赖白名单不变。
- 指标名与属性键是稳定契约；改名前先加新名并保留旧名一个 minor。