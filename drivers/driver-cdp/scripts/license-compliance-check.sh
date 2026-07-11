#!/usr/bin/env bash
# 许可合规静态检查（tasks 7.9；对应 design D3 / Risks / 蓝图 03 §9）。
#
# 断言 driver-cdp 主干未内联 nodriver（AGPL-3.0）代码或将其列为依赖：
# 本地个人使用无碍，但服务化分发（M6）会触发 AGPL 开源义务，故主干以自研 pipe
# 传输为主。如未来引入第三方，须记录许可并确认可替换为 MIT/自研。
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
driver_root="$(cd "${here}/.." && pwd)"
pkg_dir="${driver_root}/driver_cdp"

fail=0

# 1) 源码不得 import nodriver（AGPL）。
if grep -rInE '^\s*(import|from)\s+nodriver' "${pkg_dir}" >/dev/null 2>&1; then
	echo "FAIL: 检出 nodriver import（AGPL-3.0），主干不得内联" >&2
	grep -rInE '^\s*(import|from)\s+nodriver' "${pkg_dir}" >&2 || true
	fail=1
fi

# 2) 依赖清单不得列出 nodriver。剥离注释（# 之后）再匹配，避免误伤"我们不内联
#    nodriver"这类说明性注释；只在真实依赖声明行上判定。
for f in "${driver_root}/requirements.txt" "${driver_root}/pyproject.toml"; do
	if [[ -f "${f}" ]]; then
		if sed -E 's/#.*$//' "${f}" | grep -InE '(^|[^a-zA-Z_-])nodriver([^a-zA-Z_-]|$)' >/dev/null 2>&1; then
			echo "FAIL: ${f} 列出了 nodriver 依赖（AGPL-3.0）" >&2
			fail=1
		fi
	fi
done

# 3) pyproject 声明为 MIT（自研主干）。
if [[ -f "${driver_root}/pyproject.toml" ]]; then
	if ! grep -InE 'license\s*=\s*"MIT"' "${driver_root}/pyproject.toml" >/dev/null 2>&1; then
		echo "WARN: pyproject.toml 未声明 license = \"MIT\"（自研主干应为 MIT）" >&2
	fi
fi

if [[ "${fail}" -ne 0 ]]; then
	echo "license-compliance-check: FAILED" >&2
	exit 1
fi
echo "license-compliance-check: OK（主干未内联 nodriver/AGPL，依赖清单干净）"
