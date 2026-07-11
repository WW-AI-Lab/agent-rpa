#!/usr/bin/env bash
# proto 编译校验（make proto-check）：确认 api/proto 下全部契约可被 protoc 编译。
#
# 与 make proto（browsernode 的 Go stub 生成）互补：cognition.proto 的 Go 侧
# 是手写接口镜像（internal/cognition，见 cognition-port-contract design.md），
# 不生成 pb 代码、不引入 protobuf 运行时依赖，故只做编译校验。
set -euo pipefail

cd "$(dirname "$0")/.."

for f in api/proto/*.proto; do
  protoc --proto_path=api/proto --descriptor_set_out=/dev/null "$f"
  echo "OK  $f"
done
