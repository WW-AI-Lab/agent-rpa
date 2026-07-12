// store.go 定义定位器仓库的存储接口与结果类型（任务 3.1，design D3/D5，
// spec「定位器派生索引与节点级查询」「技能包真理源与索引可重建」「命中率统计接收」）。
// 调用方只经 Store 接口访问；SQLite 参考实现见 sqlite.go，迁移见 migrate.go。
package locator

import (
	"context"

	"github.com/WW-AI-Lab/Agent-RPA/internal/registry"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// Usage 是按 (kind, value) 检索到的一个使用方。
type Usage struct {
	SkillRef string
	Version  string
	NodeID   string
}

// IndexedLocator 是节点级查询结果：索引行 + 统计快照（无统计计数为零）。
// 统计身份不含 version（stats.go 契约：跨版本运行事实），
// 故同一 (kind, value) 的多版本行共享同一份 Stats。
type IndexedLocator struct {
	Version string
	Kind    skillpkg.LocatorKind
	Value   string
	Rank    float64
	Stats   Stats
}

// DriftReason 是索引与文档漂移的类别。
type DriftReason string

const (
	// DriftExtraRow：索引存在但文档没有的行（含技能/版本已不存在的孤儿行）。
	DriftExtraRow DriftReason = "extra_row"
	// DriftMissingRow：文档要求但索引缺失的行。
	DriftMissingRow DriftReason = "missing_row"
	// DriftRankMismatch：行存在但 rank 与文档不一致。
	DriftRankMismatch DriftReason = "rank_mismatch"
)

// DriftEntry 是一致性校验发现的一处索引与文档间的漂移。
type DriftEntry struct {
	SkillRef string
	Version  string
	NodeID   string
	Kind     skillpkg.LocatorKind
	Value    string
	// IndexRank / DocumentRank 仅在对应侧存在该行时有意义：
	// extra_row 无 DocumentRank，missing_row 无 IndexRank（均为零值）。
	IndexRank    float64
	DocumentRank float64
	Reason       DriftReason
}

// ConsistencyReport 是一次一致性校验的结果。索引与文档不一致时
// MUST 以技能包文档为准（spec「技能包真理源与索引可重建」），
// 恢复手段是 RebuildIndex；报告本身只描述漂移，不做任何修复。
type ConsistencyReport struct {
	Drifts []DriftEntry
}

// Consistent 表示索引与文档零漂移。
func (r *ConsistencyReport) Consistent() bool { return len(r.Drifts) == 0 }

// DocumentSource 是索引构建的真理源读取面：技能包文档 MUST 只经此接口获取，
// 本包不直读 skill_version 表——文档的存取与解释权归 skill-registry（design D5）。
// registry.Registry 天然满足本接口，无需适配层。
type DocumentSource interface {
	GetVersion(ctx context.Context, skillRef, version string) (*registry.SkillVersion, error)
	ListVersions(ctx context.Context, skillRef string) ([]*registry.SkillVersion, error)
}

// Store 是定位器仓库存储接口：派生索引（可重建）与命中统计（运行事实）
// 两个数据面的唯一访问入口（spec：MUST 经 internal/locator 自有 Go 接口管理）。
// 本接口同时是 locator 存储的后端切换点（service-mode，design D4）：SQLite
// 参考实现与 Postgres 后端在同一接口之下、schema 逐字一致，上层零改动。
type Store interface {
	// IndexVersion 把指定版本文档的交互节点 target_locators 纳入索引。
	// 重复调用幂等：同 (skill_ref, version) 的旧行被整体替换。
	IndexVersion(ctx context.Context, skillRef, version string) error

	// FindUsages 按 (kind, value) 检索使用该定位器的全部 (skill_ref, version, node_id)，
	// 输出按 skill_ref, version, node_id 升序（确定性）。
	FindUsages(ctx context.Context, kind skillpkg.LocatorKind, value string) ([]Usage, error)

	// ListNodeLocators 按 (skill_ref, node_id) 列出索引中的定位器及其统计快照；
	// 无统计行时计数为零。输出按 version, rank 降序, kind, value 排序（确定性）。
	ListNodeLocators(ctx context.Context, skillRef, nodeID string) ([]IndexedLocator, error)

	// RecordHit 上报一次步级命中（spec「命中率统计接收」）：
	// 语义是一次回放/自愈中该定位器在该步命中，MUST NOT 按底层重试次数上报。
	// 返回的错误可忽略（fire-and-forget）：失败不重试、不 panic、不阻塞、
	// 不影响调用方的执行结果与返回值（守 I-4/I-6，统计是可失去数据）。
	RecordHit(ctx context.Context, id LocatorIdentity) error

	// RecordMiss 上报一次步级未命中，语义与降级约定同 RecordHit：
	// 步级结果而非底层重试次数；返回的错误可忽略（fire-and-forget）。
	RecordMiss(ctx context.Context, id LocatorIdentity) error

	// RebuildIndex 从 DocumentSource 的全部版本文档全量重建索引
	// （spec「技能包真理源与索引可重建」）。MUST NOT 清除统计表。
	RebuildIndex(ctx context.Context) error

	// CheckConsistency 比对索引与文档，报告全部漂移。
	// 索引与文档不一致时 MUST 以技能包文档为准，恢复手段是 RebuildIndex。
	CheckConsistency(ctx context.Context) (*ConsistencyReport, error)

	// Close 释放底层存储资源。
	Close() error
}
