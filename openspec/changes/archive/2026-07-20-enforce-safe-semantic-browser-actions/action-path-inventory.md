# 安全语义动作路径盘点

## 前置状态

`harden-browser-perception-state` 已于 2026-07-20 归档，`PageState`、`snapshot_id/epoch`、blocker、candidate safety、受限 extraction 与双面投影已同步到 `openspec/specs/`。本 change 可以直接消费这些事实，不再自行推断页面安全状态。

## 契约与参数损失点

| 层级 | 当前入口 | 已确认缺口 | 本 change 归属 |
|---|---|---|---|
| BrowserNode | `api/proto/browsernode.proto` 的 `HumanClick/Type/Scroll` | request 无 `action_id`、expected epoch、select/scroll 语义 intent、wait/postcondition；response 为空，无法区分 injected/stable/asserted/unknown side effect | Wave 0 additive contract |
| Explore orchestrator | `internal/orchestrator/act.go` | `select` 降为 click 且 option 丢失；scroll direction/distance/container 丢失；unknown ref 仍可下发；无 outcome/postcondition | shared executor + Wave 2 |
| Replay interpreter | `internal/interpreter/ports.go`、`primitives.go`、`synth.go` | select option 与 scroll 参数未完整绑定；只要 RPC 无 error 就推进 action graph | Wave 1 interpreter |
| Behavior | `internal/behavior/**` | 仅消费粗粒度动作，未携带 option、container、distance、wait/postcondition；采样完成被上层误当动作完成 | Wave 1 behavior |
| Recorder / skill schema | `internal/recorder/**`、`pkg/skillpkg/**` | 未保存安全 intent、expected epoch 语义、select/scroll 完整参数、wait/postcondition；必须继续禁止逐帧轨迹和固定时序 | Wave 1/主 Agent schema 合并 |

## Driver 与危险 fallback

| 入口 | 当前行为 | 风险与修复要求 |
|---|---|---|
| `drivers/driver-cdp/driver_cdp/session.py` | ref miss 可返回 `None`；没有 session-scoped action outcome cache | unresolved/stale 必须在输入前拒绝；按 `action_id` 有界去重，close 清理 |
| `drivers/driver-cdp/driver_cdp/humanize.py::_target_center` | unresolved target 可回落 viewport center | 删除中心/history coordinate fallback；目标不可验证时零输入事件 |
| `humanize.py` type path | focus miss 后仍可能继续键入 | focus/epoch 漂移立即停止剩余输入并标 partial/unknown side effect |
| `humanize.py` scroll path | 固定约 `600px`，未保留 direction/distance/unit/container | 分段滚动必须消费完整 intent，返回实际 delta/position |
| `driver_cdp/server.py` | request 语义与 injection path 标记未完整投影，action response 为空 | 统一 intent/outcome mapper；旧空 response 只能 degraded |
| `driver_cdp/perception.py::resolve` | 解析主要登记 locator，动作前没有最终 bbox/visibility/occlusion/enabled/epoch 复核 | 最终门禁必须靠同一 ref lease 的最新页面事实；失败 `side_effect_state=none` |

## 旧测试锁定的旧行为

- 现有 BrowserNode contract suite 只证明三个 action RPC 可调用，尚未断言 additive intent/outcome、duplicate、close cache cleanup 或 legacy degraded。
- interpreter/orchestrator 测试仍把空 action response 当成功，需改为显式 stable/asserted 才推进。
- 真实 Chrome 测试只覆盖有效 click/type 与固定 scroll，缺 stale/遮挡/离屏零事件、原生 select、nested scroll、response lost/duplicate 和 production wall-clock。
- MCP cancel 测试只证明 context 传播到 fake handler，不证明 driver 已停止输入。

## 实施边界

1. Wave 0 先冻结 additive wire fields、domain types、稳定枚举和兼容规则，保持 14 RPC。
2. 探索与回放只复用一个 `SemanticActionExecutor`；driver 不拥有任务策略，inbound 不重新分类 PageState。
3. CDP 注入只能声明 `cdp_fallback`/基础拟人动作；不得借本 change 宣称 native input 或 T2 第③层完成。
4. 所有拒绝路径先证明零输入副作用；`unknown` side effect 停止，不自动生成新 `action_id` 重试。
