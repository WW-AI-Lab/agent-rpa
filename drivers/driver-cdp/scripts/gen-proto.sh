#!/usr/bin/env bash
# 从 browsernode-contract 的 api/proto/browsernode.proto 生成 Python stub。
# 可复跑：删除生成物后重跑结果一致（对应 tasks 1.2）。
# 契约唯一真理源在 api/proto/browsernode.proto，本脚本不修改契约（守 I-1）。
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
driver_root="$(cd "${here}/.." && pwd)"
repo_root="$(cd "${driver_root}/../.." && pwd)"
proto_dir="${repo_root}/api/proto"
out_dir="${driver_root}/driver_cdp/proto"

mkdir -p "${out_dir}"

python -m grpc_tools.protoc \
	-I "${proto_dir}" \
	--python_out="${out_dir}" \
	--grpc_python_out="${out_dir}" \
	"${proto_dir}/browsernode.proto"

# grpc_tools 默认生成顶层绝对 import（`import browsernode_pb2`），要求生成目录在
# sys.path 上。改为包内相对 import，使 driver_cdp.proto 可作为普通包被导入。
grpc_file="${out_dir}/browsernode_pb2_grpc.py"
python - "${grpc_file}" <<'PY'
import re, sys
path = sys.argv[1]
with open(path, "r", encoding="utf-8") as fh:
    src = fh.read()
src = re.sub(
    r"^import browsernode_pb2 as (\w+)$",
    r"from driver_cdp.proto import browsernode_pb2 as \1",
    src,
    flags=re.MULTILINE,
)
with open(path, "w", encoding="utf-8") as fh:
    fh.write(src)
PY

echo "generated: ${out_dir}/browsernode_pb2.py, ${out_dir}/browsernode_pb2_grpc.py"
