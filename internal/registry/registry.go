package registry

import (
	"context"
	"errors"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// 本文件是 skill-registry 存储接口契约（skill-package-schema 任务 4.1，Wave 1 冻结）。
// 存储访问必须经此接口抽象（spec：存储 schema 可移植）；SQLite 为参考实现。

// 哨兵错误：调用方按错误类别决定重试/回退，不感知存储引擎细节。
var (
	ErrSkillNotFound      = errors.New("registry: skill not found")
	ErrVersionNotFound    = errors.New("registry: skill version not found")
	ErrVersionConflict    = errors.New("registry: version already exists")
	ErrVersionNotGreater  = errors.New("registry: version must be strictly greater than current max")
	ErrValidationFailed   = errors.New("registry: skill package failed validation")
	ErrSemverViolation    = errors.New("registry: semver increment rule violated")
	ErrIllegalTransition  = errors.New("registry: illegal status transition")
	ErrEvidenceRequired   = errors.New("registry: shadow replay evidence required")
	ErrEvidenceFailed     = errors.New("registry: shadow replay evidence reports failure")
	ErrTrustScoreRange    = errors.New("registry: trust_score out of range [0,1]")
	ErrSiteMemoryNotFound = errors.New("registry: site memory not found")
)

// Skill 是 SKILL 实体（蓝图 05 §5）。
type Skill struct {
	SkillRef   string
	Site       string
	TrustScore float64
}

// SkillVersion 是 SKILL_VERSION 实体：整包 JSON 文档 + 状态 + 前驱 diff。
type SkillVersion struct {
	SkillRef     string
	Version      string
	Status       skillpkg.Status
	DiffFromPrev skillpkg.Diff
	Document     []byte // 入库时通过校验的完整技能包 JSON
	Evidence     *ShadowReplayEvidenceSummary
}

// SiteMemory 是 SITE_MEMORY 实体：站点 → 最优隐身档/身份（蓝图 03/05）。
type SiteMemory struct {
	Domain       string
	BestTier     string
	BestIdentity string
}

// ShadowReplayEvidence 是 trialing→published 门禁凭据（设计 D5）：
// registry 不触发回放，只验证迁移请求携带的影子回放结果。
// 防伪强度（run 签名）留待 M4 Run 模型定型（design Open Questions）。
type ShadowReplayEvidence struct {
	RunRef        string // 影子回放 run 引用
	AllAssertions bool   // 全部断言通过
	Summary       string // 结果摘要
}

// ShadowReplayEvidenceSummary is the minimum persisted governance fact. It
// deliberately excludes replay output, arbitrary logs and caller free text.
type ShadowReplayEvidenceSummary struct {
	RunRef        string
	AllAssertions bool
	Summary       string
	RecordedAt    time.Time
}

// SkillListFilter 是清单枚举的过滤条件（mcp-agent-interface：技能清单枚举读
// 接口）。零值字段不参与过滤。
type SkillListFilter struct {
	// Site 非空时只返回该站点的技能。
	Site string
	// PublishedOnly 为 true 时排除无 published 版本的技能。
	PublishedOnly bool
}

// SkillListing 是枚举返回的单条技能摘要：SKILL 实体 + 当前 published 版本
// 引用（多个 published 版本时取 semver 最大者；无则为空串）。
type SkillListing struct {
	Skill
	PublishedVersion string
}

// Registry 是技能注册表存储接口。实现必须保证：
//   - RegisterVersion 是唯一写入口：入库前强制调用 skillpkg.Validate，
//     校验失败拒收（ErrValidationFailed）且不产生任何记录；
//   - 版本写入与 diff 计算在同一事务内原子提交；
//   - deprecated 版本保留可查，禁止物理删除。
//
// 本接口是控制面存储的后端切换点（service-mode，spec「存储 schema 可移植」
// 的兑现缝）：SQLite 参考实现（store.go）与 Postgres 后端（pg.go）在同一
// 接口之下、schema 逐字一致，上层调用方不感知具体引擎。
type Registry interface {
	// RegisterVersion 校验并写入一个新技能版本（skill 不存在时创建），
	// 计算并持久化与前一最大版本的 diff，执行 semver 递增规则（设计 D4）。
	RegisterVersion(ctx context.Context, doc []byte) (*SkillVersion, error)

	// GetSkill 按 skill_ref 查询 SKILL 实体。
	GetSkill(ctx context.Context, skillRef string) (*Skill, error)

	// ListSkills 只读枚举全部 SKILL（skill_ref/site/trust_score）及各自当前
	// published 版本引用，按 skill_ref 升序（mcp-agent-interface 追加的向后
	// 兼容扩展；纯读、零写入、零 LLM）。
	ListSkills(ctx context.Context, f SkillListFilter) ([]*SkillListing, error)

	// GetVersion 按 skill_ref + version 精确查询版本（含完整文档与 diff）。
	GetVersion(ctx context.Context, skillRef, version string) (*SkillVersion, error)

	// ListVersions 按 skill_ref 返回全部版本（含 deprecated），semver 升序。
	ListVersions(ctx context.Context, skillRef string) ([]*SkillVersion, error)

	// GetDiff 查询 fromVersion → toVersion 的持久化节点级 diff。
	// 仅支持相邻版本对（diff_from_prev 的数据基础）。
	GetDiff(ctx context.Context, skillRef, fromVersion, toVersion string) (*skillpkg.Diff, error)

	// TransitionStatus 执行版本状态迁移（draft→trialing→published→deprecated）。
	// trialing→published 必须携带影子回放通过凭据；trialing→draft 回退允许；
	// 非法迁移返回 ErrIllegalTransition。
	TransitionStatus(ctx context.Context, skillRef, version string, to skillpkg.Status, evidence *ShadowReplayEvidence) error

	// GetTrustScore / SetTrustScore 读写技能信任分；越界返回 ErrTrustScoreRange。
	GetTrustScore(ctx context.Context, skillRef string) (float64, error)
	SetTrustScore(ctx context.Context, skillRef string, score float64) error

	// PutSiteMemory / GetSiteMemory 按 domain 读写站点记忆。
	PutSiteMemory(ctx context.Context, mem SiteMemory) error
	GetSiteMemory(ctx context.Context, domain string) (*SiteMemory, error)

	// GetSiteMemoryForSkill 按技能 manifest.site 关联查询站点记忆。
	GetSiteMemoryForSkill(ctx context.Context, skillRef string) (*SiteMemory, error)

	// Close 释放底层存储资源。
	Close() error
}
