#!/usr/bin/env bash
# 四域覆盖率断言（spec §1.1/§6.1）：任一域低于其门槛即非零退出。make check 调用。
#
# 口径：语句加权覆盖率——sum(该域已覆盖块的 numStmt) / sum(该域全部块的
# numStmt)，与 `go tool cover -func` 末行总体百分比、`go test -cover` 的官方
# 口径一致。**不是**逐函数百分比的平均：那种算法让两语句的薄函数和两百语句
# 的复杂函数同权，会系统性抬高读数（评审 2026-12-06 指出的原实现缺陷）。
set -euo pipefail
OUT="${1:-coverage.out}"
[ -f "$OUT" ] || { echo "cover-domain: $OUT missing — run 'go test -coverprofile=$OUT ./...' first" >&2; exit 2; }
fail=0
check() { # name regex floor
  local name="$1" rx="$2" floor="$3"
  local agg
  # coverage.out 每行：path:startLine.startCol,endLine.endCol numStatements count
  # 首行是 mode: set|count|atomic（无语句数字段），跳过。
  agg=$(awk -v rx="$rx" '
    NR == 1 { next }
    {
      n = split($1, parts, ":")
      if (n >= 2 && parts[1] ~ rx) {
        total += $2
        if ($3 + 0 > 0) covered += $2
      }
    }
    END { if (total > 0) printf "%.1f", 100 * covered / total; else print "NA" }
  ' "$OUT")
  if [ "$agg" = "NA" ]; then echo "cover-domain: $name NO STATEMENTS MATCHED ($rx)" >&2; fail=1; return; fi
  local ok
  ok=$(awk -v a="$agg" -v f="$floor" 'BEGIN{print (a+0 >= f+0) ? 1 : 0}')
  if [ "$ok" = "1" ]; then
    echo "cover-domain: $name ${agg}% OK (floor ${floor}%, statement-weighted)"
  else
    echo "cover-domain: $name ${agg}% < ${floor}% (statement-weighted)" >&2
    fail=1
  fi
}
# 门槛按语句加权口径重新标定（2026-12-06）：旧值 80% 是对逐函数平均读数的
# 门槛，与真实语句覆盖率不可比；此处数值为当前实测值向下取整留出的回归余量。
check "webhook"    'runtime/webhook|provider/webhook' 80
check "transport"  'transport/(retry|etag|client)\.go$' 80
check "gitbackend" 'gitbackend/' 80
check "pageiter"   'pageiter' 80
exit $fail