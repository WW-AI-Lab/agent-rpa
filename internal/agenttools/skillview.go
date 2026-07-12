// skillview.go 是技能检索与查看三工具的语义本体（mcp-agent-interface
// 任务 3.1，design D7/D8，spec「技能检索与查看工具（Skills 对齐发现）」）；
// search.go 的三个 handler 函数体薄委托到本文件（search.go 契约冻结）。
//
// 三工具全程确定性、零 LLM（I-4）：匹配是纯子串计分，语义理解归 Agent 侧。
// search_skills 只返回 manifest 摘要 + io schema，动作图/定位器/溯源对 Agent
// 不可见（蓝图 06 §3）；get_skill/diff_skill 透传经 skillpkg I-5 校验入库的
// 文档与 diff，出口天然只见 %vault:...% 占位。
package agenttools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/WW-AI-Lab/Agent-RPA/internal/registry"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// skillHit 是 search_skills 的单条返回：只含发现所需信息。io_schema 直接
// 复用 skillpkg.IO（inputs/secrets/output_schema）；secrets 本身即
// %vault:...% 占位列表，透传不引入明文（I-5）。
type skillHit struct {
	SkillRef string      `json:"skill_ref"`
	Desc     string      `json:"desc"`
	Trust    float64     `json:"trust"`
	IOSchema skillpkg.IO `json:"io_schema"`
}

// searchSkillsResult 固定 {"skills": [...]} 形状；空结果是空列表而非 null
// ——空集是 Agent 转向 explore_task 的信号，不是错误（spec 场景）。
type searchSkillsResult struct {
	Skills []skillHit `json:"skills"`
}

type getSkillResult struct {
	SkillRef string          `json:"skill_ref"`
	Version  string          `json:"version"`
	Status   skillpkg.Status `json:"status"`
	Document map[string]any  `json:"document"`
}

type diffSkillResult struct {
	SkillRef string         `json:"skill_ref"`
	From     string         `json:"from"`
	To       string         `json:"to"`
	Diff     *skillpkg.Diff `json:"diff"`
}

func searchSkillsImpl(ctx context.Context, deps Deps, call *Call) (any, error) {
	if deps.Skills == nil {
		return nil, Errf(CodeUnavailable, "skill-registry 读面未装配，search_skills 不可用")
	}
	query, err := requireString(call.Args, "query")
	if err != nil {
		return nil, err
	}
	site, err := argString(call.Args, "site")
	if err != nil {
		return nil, err
	}

	listings, err := deps.Skills.ListSkills(ctx, registry.SkillListFilter{Site: site, PublishedOnly: true})
	if err != nil {
		return nil, err
	}

	tokens := strings.Fields(strings.ToLower(query))
	type scoredHit struct {
		hit   skillHit
		score int
	}
	candidates := make([]scoredHit, 0, len(listings))
	for _, l := range listings {
		// PublishedOnly 过滤的兜底：无 published 版本不入候选。
		if l.PublishedVersion == "" {
			continue
		}
		ver, err := deps.Skills.GetVersion(ctx, l.SkillRef, l.PublishedVersion)
		if err != nil {
			// 枚举与取版本之间注册表可能变化（如并发下架）：单条消失按快照
			// 语义跳过，不使整次检索失败；其余错误原样上抛（协议级）。
			if errors.Is(err, registry.ErrSkillNotFound) || errors.Is(err, registry.ErrVersionNotFound) {
				continue
			}
			return nil, err
		}
		pkg, err := skillpkg.Parse(ver.Document)
		if err != nil {
			// 入库文档必经 skillpkg 校验，解析失败是存储不一致，按协议错误上抛。
			return nil, fmt.Errorf("agenttools: 解析技能 %s@%s 文档失败: %w", l.SkillRef, l.PublishedVersion, err)
		}
		score := matchScore(tokens, &pkg.Manifest)
		if score == 0 {
			continue
		}
		candidates = append(candidates, scoredHit{
			hit: skillHit{
				SkillRef: l.SkillRef,
				Desc:     pkg.Manifest.Description,
				Trust:    l.TrustScore,
				IOSchema: pkg.IO,
			},
			score: score,
		})
	}
	// 确定性全序：匹配分降序 → trust_score 降序 → skill_ref 升序。
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].score != candidates[j].score {
			return candidates[i].score > candidates[j].score
		}
		if candidates[i].hit.Trust != candidates[j].hit.Trust {
			return candidates[i].hit.Trust > candidates[j].hit.Trust
		}
		return candidates[i].hit.SkillRef < candidates[j].hit.SkillRef
	})
	hits := make([]skillHit, 0, len(candidates))
	for _, c := range candidates {
		hits = append(hits, c.hit)
	}
	return searchSkillsResult{Skills: hits}, nil
}

// matchScore 是确定性子串命中计分：query 词（已小写）命中 manifest 一个
// 发现字段计 1 分。只做机械匹配，语义理解归 Agent 侧（I-4/I-6）。
func matchScore(tokens []string, m *skillpkg.Manifest) int {
	fields := [...]string{
		strings.ToLower(m.Name),
		strings.ToLower(m.Description),
		strings.ToLower(m.WhenToUse),
		strings.ToLower(m.Site),
	}
	score := 0
	for _, tok := range tokens {
		for _, f := range fields {
			if strings.Contains(f, tok) {
				score++
			}
		}
	}
	return score
}

func getSkillImpl(ctx context.Context, deps Deps, call *Call) (any, error) {
	if deps.Skills == nil {
		return nil, Errf(CodeUnavailable, "skill-registry 读面未装配，get_skill 不可用")
	}
	skillRef, err := requireString(call.Args, "skill_ref")
	if err != nil {
		return nil, err
	}
	version, err := argString(call.Args, "version")
	if err != nil {
		return nil, err
	}
	if version == "" {
		version, err = resolveViewVersion(ctx, deps.Skills, skillRef)
		if err != nil {
			return nil, err
		}
	}
	ver, err := deps.Skills.GetVersion(ctx, skillRef, version)
	if err != nil {
		return nil, skillNotFoundEnvelope(err, "技能 %s 的版本 %s 不存在", skillRef, version)
	}
	var doc map[string]any
	if err := json.Unmarshal(ver.Document, &doc); err != nil {
		return nil, fmt.Errorf("agenttools: 解码技能 %s@%s 文档失败: %w", skillRef, version, err)
	}
	return getSkillResult{SkillRef: skillRef, Version: version, Status: ver.Status, Document: doc}, nil
}

// resolveViewVersion 解析 get_skill 缺省版本：优先 published 中 semver 最大者；
// 无 published 时取全体 semver 最大版本（status 如实返回，供 Agent 自行判断
// 可用性）；技能不存在归入 SKILL_NOT_FOUND 信封。不依赖 ListVersions 的排序
// 承诺，用 CompareVersions 自行取最大，兼容任意实现。
func resolveViewVersion(ctx context.Context, cat SkillCatalog, skillRef string) (string, error) {
	versions, err := cat.ListVersions(ctx, skillRef)
	if err != nil {
		return "", skillNotFoundEnvelope(err, "技能 %s 不存在", skillRef)
	}
	if len(versions) == 0 {
		return "", Errf(CodeSkillNotFound, "技能 %s 不存在", skillRef)
	}
	var published, latest string
	for _, v := range versions {
		if latest == "" || skillpkg.CompareVersions(v.Version, latest) > 0 {
			latest = v.Version
		}
		if v.Status == skillpkg.StatusPublished &&
			(published == "" || skillpkg.CompareVersions(v.Version, published) > 0) {
			published = v.Version
		}
	}
	if published != "" {
		return published, nil
	}
	return latest, nil
}

func diffSkillImpl(ctx context.Context, deps Deps, call *Call) (any, error) {
	if deps.Skills == nil {
		return nil, Errf(CodeUnavailable, "skill-registry 读面未装配，diff_skill 不可用")
	}
	skillRef, err := requireString(call.Args, "skill_ref")
	if err != nil {
		return nil, err
	}
	from, err := requireString(call.Args, "from")
	if err != nil {
		return nil, err
	}
	to, err := requireString(call.Args, "to")
	if err != nil {
		return nil, err
	}
	d, err := deps.Skills.GetDiff(ctx, skillRef, from, to)
	if err != nil {
		return nil, skillNotFoundEnvelope(err, "技能 %s 或版本对 %s→%s 不存在", skillRef, from, to)
	}
	return diffSkillResult{SkillRef: skillRef, From: from, To: to, Diff: d}, nil
}

// skillNotFoundEnvelope 把 registry 的 not-found 哨兵折算为 SKILL_NOT_FOUND
// 语义信封（design D8）；其余错误原样返回（协议级）。
func skillNotFoundEnvelope(err error, format string, args ...any) error {
	if errors.Is(err, registry.ErrSkillNotFound) || errors.Is(err, registry.ErrVersionNotFound) {
		return Errf(CodeSkillNotFound, format, args...)
	}
	return err
}
