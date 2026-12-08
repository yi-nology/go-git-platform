# Benchmark baselines

`baseline-<goos>-<goarch>.txt` 是 `benchmark` workflow 的对比基线，按
平台匹配：CI（ubuntu）只读 `baseline-linux-amd64.txt`，darwin 文件是开发
机参考。基准必须来自与 CI 同类的干净机器——共享 runner 的噪声很大，
本机高负载时生成的数字不可作门禁基线。

## 生成/更新 CI 基线

1. 把 `benchmark` workflow 推到 main；
2. `gh workflow run benchmark.yml --ref main`；
3. 下载 run 的 `benchmarks` artifact，把 `bench.txt` 提交为
   `docs/benchmarks/baseline-linux-amd64.txt`；
4. 之后每周一与 PR 路径触发的 run 会自动对比并写入 Job Summary。

## 本机构建对比

```sh
make bench > /tmp/bench-new.txt
benchstat docs/benchmarks/baseline-darwin-arm64.txt /tmp/bench-new.txt
```

`make bench` 覆盖 transport / runtime / gitbackend；mcp 的 benchmark 在
`mcp/` 独立模块内单独跑（workflow 已覆盖）。

## 判定口径

- 默认 report-only：benchstat 表格进 Job Summary，不阻断 PR。
- 严格模式：仓库变量 `BENCH_STRICT=true` 开启；`BENCH_THRESHOLD_PCT`
  覆盖阈值（默认 50%）。任一 `+N%` 单元超过阈值即红。
- 噪声纪律：benchstat 需要 ≥6 个样本才有置信区间；workflow 默认
  `-count=6 -benchtime=200ms`。单次高负载 run 的红色先复跑再下结论。