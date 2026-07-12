// search.go 实现技能检索与查看三工具（mcp-agent-interface 任务 3.1，
// design D7，spec「技能检索与查看工具（Skills 对齐发现）」）：
// 确定性关键词匹配 + trust_score 排序，全程零 LLM（I-4）；
// 返回只含发现所需信息，不暴露动作图内部细节；全出口只见 %vault:...% 占位。
package agenttools

import (
	"context"
)

func registerSearchTools(reg *Registry, deps Deps) error {
	tools := []Tool{
		{
			Name: "search_skills",
			Description: "按关键词检索已结晶的技能（确定性匹配 manifest 的 name/description/when_to_use/site，" +
				"按匹配度与 trust_score 排序，零 LLM）。找不到合适技能时改用 explore_task 探索。",
			InputSchema: objectSchema(map[string]any{
				"query": map[string]any{"type": "string", "description": "检索关键词（空格分词，任一命中即候选）"},
				"site":  map[string]any{"type": "string", "description": "可选：限定目标站点"},
			}, "query"),
			Handler: func(ctx context.Context, call *Call) (any, error) {
				return searchSkills(ctx, deps, call)
			},
		},
		{
			Name: "get_skill",
			Description: "查看技能定义（manifest/io/动作图）供 Review；version 缺省解析当前 published 版本。" +
				"机密仅以 %vault:...% 占位出现。",
			InputSchema: objectSchema(map[string]any{
				"skill_ref": map[string]any{"type": "string", "description": "技能引用（name@site）"},
				"version":   map[string]any{"type": "string", "description": "可选：指定版本，缺省 published"},
			}, "skill_ref"),
			Handler: func(ctx context.Context, call *Call) (any, error) {
				return getSkill(ctx, deps, call)
			},
		},
		{
			Name:        "diff_skill",
			Description: "查看技能两个相邻版本间的节点级结构化 diff（自愈回写审计的数据源）。",
			InputSchema: objectSchema(map[string]any{
				"skill_ref": map[string]any{"type": "string"},
				"from":      map[string]any{"type": "string", "description": "起始版本"},
				"to":        map[string]any{"type": "string", "description": "目标版本"},
			}, "skill_ref", "from", "to"),
			Handler: func(ctx context.Context, call *Call) (any, error) {
				return diffSkill(ctx, deps, call)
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

// searchSkills / getSkill / diffSkill 语义本体见 skillview.go（任务 3.1）。

func searchSkills(ctx context.Context, deps Deps, call *Call) (any, error) {
	return searchSkillsImpl(ctx, deps, call)
}

func getSkill(ctx context.Context, deps Deps, call *Call) (any, error) {
	return getSkillImpl(ctx, deps, call)
}

func diffSkill(ctx context.Context, deps Deps, call *Call) (any, error) {
	return diffSkillImpl(ctx, deps, call)
}
