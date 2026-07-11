"""secretRef 解引用（守 I-5；tasks 3.4）。

机密只进 Vault；技能包/日志/gRPC 边界只见 `%vault:...%` 占位。驱动在**本地内存**
把 secretRef 解引用为明文并仅经 CDP 输入注入，明文 SHALL NOT：
- 出现在 gRPC 请求/响应（契约用 oneof{text|secret_ref}，明文根本不进 request）；
- 出现在日志（本模块不 log 明文）；
- 落盘（SaveState 只存状态引用）。

本 change 不实现完整 Vault 服务（属 orchestration/vault 组件）；此处提供解析接口
与一个基于环境变量的本地后端，保证 I-5 的边界性质可被端到端验证。
"""

from __future__ import annotations

import os
import re
from typing import Protocol

# %vault:path/to/secret% 占位格式。
_VAULT_RE = re.compile(r"^%vault:(?P<path>[^%]+)%$")


class SecretResolver(Protocol):
    def resolve(self, secret_ref: str) -> str:
        ...


class EnvSecretResolver:
    """本地后端：把 `%vault:a/b%` 映射到环境变量 `PRAXIS_VAULT_a_b`。

    仅用于本地开发/测试；生产由 orchestration 的 Vault 组件提供实现（同一接口）。
    解析失败抛 KeyError（调用方决定升级/拒绝），绝不把 ref 原文当明文注入。
    """

    _PREFIX = "PRAXIS_VAULT_"

    def resolve(self, secret_ref: str) -> str:
        m = _VAULT_RE.match(secret_ref)
        if not m:
            raise ValueError(f"非法 secretRef 格式（应为 %vault:...%）: {secret_ref!r}")
        path = m.group("path")
        env_key = self._PREFIX + re.sub(r"[^A-Za-z0-9]", "_", path)
        try:
            return os.environ[env_key]
        except KeyError as exc:
            raise KeyError(
                f"未在本地 Vault 后端找到 secretRef（缺环境变量 {env_key}）"
            ) from exc


def is_secret_ref(value: str) -> bool:
    return bool(_VAULT_RE.match(value or ""))
