// session_tools.go 实现低层会话双工具（mcp-agent-interface 任务 4.1，spec
// 「低层工具 open_session 与 close_session」）：会话即低层探索 Run——
// open 经 ExploreService.CreateRun 绑定隐身会话与录制上下文；close 携带
// save_as 走 Complete 结晶、否则 Abandon（轨迹保留、释放会话）。
package agenttools

import (
	"context"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/internal/orchestrator"
)

func registerSessionTools(reg *Registry, deps Deps) error {
	tools := []Tool{
		{
			Name: "open_session",
			Description: "打开一个低层探索会话（绑定隐身浏览器会话与录制上下文），返回 session 引用。" +
				"后续 observe/act/extract 以该引用驱动；工具面零隐式动作，首次导航请显式 act(navigate)。" +
				"intent_params 声明本次探索的可变参数（如 {\"keyword\":\"机械键盘\"}）——act 键入命中参数值时" +
				"自动标注输入来源，结晶期据此把该输入提升为技能变量（run_skill 换参复用的前提）。",
			InputSchema: objectSchema(map[string]any{
				"domain":   map[string]any{"type": "string", "description": "目标站点域"},
				"intent":   map[string]any{"type": "string", "description": "可选：本次探索的意图说明（进录制 meta，结晶产物命名来源）"},
				"identity": map[string]any{"type": "string", "description": "可选：身份 profile 别名"},
				"tier":     map[string]any{"type": "string", "enum": []any{"T0", "T1", "T2", "T3"}, "description": "可选：隐身档位"},
				"intent_params": map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"},
					"description": "可选：意图可变参数（变量名 → 本次取值），供结晶期参数化"},
			}, "domain"),
			Handler: func(ctx context.Context, call *Call) (any, error) {
				return openSession(ctx, deps, call)
			},
		},
		{
			Name: "close_session",
			Description: "关闭低层会话并释放浏览器资源：携带 save_as 时把录制轨迹结晶为技能（返回技能引用）；" +
				"未携带时按放弃语义收尾（轨迹保留供审计，不结晶）。",
			InputSchema: objectSchema(map[string]any{
				"session": map[string]any{"type": "string", "description": "open_session 返回的会话引用"},
				"save_as": map[string]any{"type": "string", "description": "可选：结晶技能名（name@site）"},
			}, "session"),
			Handler: func(ctx context.Context, call *Call) (any, error) {
				return closeSession(ctx, deps, call)
			},
		},
	}
	for _, t := range tools {
		if err := reg.Register(t); err != nil {
			return err
		}
	}
	return nil
}

// tierFromString 把工具入参档位映射为契约枚举；空/未知值 → unspecified
// （档位归底座缺省策略，工具层不发明档位语义）。
func tierFromString(s string) browsernode.Tier {
	switch s {
	case "T0":
		return browsernode.Tier_TIER_T0
	case "T1":
		return browsernode.Tier_TIER_T1
	case "T2":
		return browsernode.Tier_TIER_T2
	case "T3":
		return browsernode.Tier_TIER_T3
	default:
		return browsernode.Tier_TIER_UNSPECIFIED
	}
}

// openSessionResult 是 open_session 的成功 payload：session 即探索 run_id
// （会话即 Run），browser_session 是绑定的隐身浏览器会话引用。
type openSessionResult struct {
	Session        string `json:"session"`
	BrowserSession string `json:"browser_session"`
}

func openSession(ctx context.Context, deps Deps, call *Call) (any, error) {
	domain, err := requireString(call.Args, "domain")
	if err != nil {
		return nil, err
	}
	intent, err := argString(call.Args, "intent")
	if err != nil {
		return nil, err
	}
	identity, err := argString(call.Args, "identity")
	if err != nil {
		return nil, err
	}
	tier, err := argString(call.Args, "tier")
	if err != nil {
		return nil, err
	}
	intentParams, err := argStringMap(call.Args, "intent_params")
	if err != nil {
		return nil, err
	}
	if deps.Explore == nil {
		return nil, Errf(CodeUnavailable, "open_session 依赖 explore 能力未装配")
	}
	if intent == "" {
		intent = "agent low-level session"
	}
	res, err := deps.Explore.CreateRun(ctx, orchestrator.CreateRunRequest{
		Intent: intent,
		Site:   domain,
		// IntentParams 供 act 缺省输入来源标注（值命中 → intent_param），
		// 结晶期据此参数化——run_skill 换参复用的链路起点（I-2 半边）。
		IntentParams: intentParams,
		Profile:      identity,
		Tier:         tierFromString(tier),
	})
	if err != nil {
		// CreateRun 失败是协议级结构化错误（如无驱动环境的 ErrNoTransport），
		// 原样透传不信封化。
		return nil, err
	}
	// 归属登记先于任何后续认知可能：attached 路由自 Run 起点生效。
	call.registerRun(res.RunID)
	return openSessionResult{Session: res.RunID, BrowserSession: res.SessionID}, nil
}

// closeSessionResult 是 close_session 的成功 payload。RequestedName 只是
// save_as 的留痕：当前 Complete 接缝无"期望技能名"通道，结晶产物名由轨迹
// meta（intent/site）经结晶器推导，以 skill_ref 为准（v1 边界：save_as 只
// 作"是否结晶"开关 + 期望名留痕）。
type closeSessionResult struct {
	Session       string `json:"session"`
	Crystallized  bool   `json:"crystallized"`
	SkillRef      string `json:"skill_ref,omitempty"`
	Version       string `json:"version,omitempty"`
	RequestedName string `json:"requested_name,omitempty"`
}

func closeSession(ctx context.Context, deps Deps, call *Call) (any, error) {
	session, err := requireString(call.Args, "session")
	if err != nil {
		return nil, err
	}
	saveAs, err := argString(call.Args, "save_as")
	if err != nil {
		return nil, err
	}
	if deps.Explore == nil {
		return nil, Errf(CodeUnavailable, "close_session 依赖 explore 能力未装配")
	}
	// 会话语义结束（结晶成败/放弃/Run 已终态均是），归属登记一律释放；
	// Run 不存在时释放未登记引用无副作用。
	defer call.releaseRun(session)

	if saveAs == "" {
		if err := deps.Explore.Abandon(ctx, session); err != nil {
			// Run 不存在/状态错误是协议级错误，原样透传。
			return nil, err
		}
		return closeSessionResult{Session: session, Crystallized: false}, nil
	}

	outcome, err := deps.Explore.Complete(ctx, session)
	if err != nil {
		// 只有 Run 确实进入 crystallize_failed（会话已释放、轨迹保留）才是
		// 结晶失败信封；Run 不存在/状态错误原样透传为协议错误。
		if st, ok := deps.Explore.State(session); ok && st == orchestrator.RunCrystallizeFailed {
			return nil, &ToolError{
				Code:    CodeCrystallizeFailed,
				RunID:   session,
				Reason:  err.Error(),
				Message: "结晶失败，轨迹保留供审计",
			}
		}
		return nil, err
	}
	return closeSessionResult{
		Session:       session,
		Crystallized:  true,
		SkillRef:      outcome.SkillRef,
		Version:       outcome.Version,
		RequestedName: saveAs,
	}, nil
}
