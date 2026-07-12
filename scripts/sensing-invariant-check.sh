#!/usr/bin/env bash
# multimodal-sensing 不变量静态校验（tasks 7.1 / 7.2 静态半边）。
#
# I-1：internal/sensing/** 不得 import 任何具体驱动库（patchright / CDP 客户端
#      / playwright 等）与 drivers/ 代码——一切采集只经 BrowserNode 契约 stub。
# I-4：融合原语路径（internal/sensing/fuse*.go）不得 import internal/cognition
#      （零 LLM / 零 Cognition Port 调用的结构性保证；运行时半边由
#      invariant 测试覆盖）。
set -euo pipefail

cd "$(dirname "$0")/.."

fail=0

# --- I-1：传递依赖闭包中不允许出现驱动实现 -------------------------------
deps="$(go list -deps ./internal/sensing/)"
banned_patterns=(
  '^github.com/WW-AI-Lab/Agent-RPA/drivers/'
  'patchright'
  'playwright'
  'chromedp'
  'nodriver'
)
for pat in "${banned_patterns[@]}"; do
  if hits="$(printf '%s\n' "$deps" | grep -E "$pat")"; then
    echo "FAIL [I-1] internal/sensing 依赖闭包中出现驱动实现: $hits"
    fail=1
  fi
done

# --- I-4：融合路径不 import cognition（融合原语必须与认知面彻底解耦） -----
for f in internal/sensing/fuse*.go; do
  [ -e "$f" ] || continue
  if grep -n '"github.com/WW-AI-Lab/Agent-RPA/internal/cognition"' "$f" >/dev/null; then
    echo "FAIL [I-4] 融合原语文件 $f import 了 internal/cognition"
    fail=1
  fi
done

# --- 回放零多模态开销（7.5 结构半边）：回放/批量路径不依赖 sensing ---------
# interpreter（0 Token 回放解释器）与 batch（批量执行）的依赖闭包中不得出现
# internal/sensing——多模态是"探索与自愈"的按需能力，回放正常路径结构上
# 触不到它（蓝图 12 §6）。
for pkg in ./internal/interpreter/ ./internal/batch/; do
  if go list -deps "$pkg" | grep -q '^github.com/WW-AI-Lab/Agent-RPA/internal/sensing$'; then
    echo "FAIL [replay-zero-overhead] $pkg 依赖 internal/sensing（回放路径不得引入多模态开销）"
    fail=1
  fi
done

# --- I-4 加固：整个 sensing 包不得触及 LLM/网络客户端类依赖 ----------------
if hits="$(printf '%s\n' "$deps" | grep -E 'openai|anthropic|net/http$' )"; then
  # net/http 出现在标准库依赖闭包中很常见（grpc 传递引入），只有 sensing
  # 自身直接 import 才算违规，故此处只查直接 import。
  direct="$(go list -f '{{ join .Imports "\n" }}' ./internal/sensing/)"
  if printf '%s\n' "$direct" | grep -E '^net/http$|openai|anthropic' >/dev/null; then
    echo "FAIL [I-4] internal/sensing 直接 import 了 LLM/HTTP 客户端: $(printf '%s\n' "$direct" | grep -E '^net/http$|openai|anthropic')"
    fail=1
  fi
fi

if [ "$fail" -ne 0 ]; then
  exit 1
fi
echo "sensing-invariant-check: OK（I-1 无驱动依赖；I-4 融合路径无认知依赖）"
