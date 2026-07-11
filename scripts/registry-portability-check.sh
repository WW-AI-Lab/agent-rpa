#!/usr/bin/env bash
# 存储可移植性静态检查（skill-package-schema 任务 6.4，spec「存储 schema 可移植」）：
#   1. internal/registry 的 SQL 不使用 SQLite 专有特性（换 Postgres 时 DDL 不变，蓝图 05 §8）；
#   2. SQLite 驱动 import 只允许出现在参考实现 store.go；
#      其余代码（含全部测试）只经 Registry 接口访问。
set -euo pipefail

cd "$(dirname "$0")/.."

fail=0

# 1. SQLite 专有 SQL 特性黑名单（排除注释行，注释可以提及这些词）。
pattern='WITHOUT ROWID|AUTOINCREMENT|PRAGMA|json_extract|json_each|json_set|sqlite_master'
hits=$(grep -rnE "$pattern" internal/registry --include='*.go' | grep -vE '^\S+:[0-9]+:\s*//' || true)
if [[ -n "$hits" ]]; then
  echo "FAIL: SQLite 专有特性出现在 internal/registry SQL 中："
  echo "$hits"
  fail=1
else
  echo "OK  internal/registry 未使用 SQLite 专有 SQL 特性"
fi

# 2. 驱动 import 白名单：modernc.org/sqlite 只允许在 store.go（参考实现）。
hits=$(grep -rln 'modernc.org/sqlite' --include='*.go' . | grep -v '^\./internal/registry/store.go$' || true)
if [[ -n "$hits" ]]; then
  echo "FAIL: SQLite 驱动被 store.go 之外的代码 import（调用方必须只经 Registry 接口）："
  echo "$hits"
  fail=1
else
  echo "OK  SQLite 驱动 import 仅限 internal/registry/store.go"
fi

exit $fail
