package skillpkg

// 本文件是 diff/semver 的共享数据契约（Wave 1 冻结）：
// registry 持久化 Diff（diff_from_prev），未来 diff_skill MCP 工具与人类 CLI 复用。
// 计算函数实现见 diff.go / semver.go。

// Diff 是两个技能包版本间的节点级结构化 diff（蓝图 07 §7）。
// 首版（无前驱）的 diff 为空。
type Diff struct {
	Added    []string           `json:"added,omitempty"`
	Removed  []string           `json:"removed,omitempty"`
	Modified []NodeModification `json:"modified,omitempty"`
}

// Empty 表示两版本动作图无差异。
func (d *Diff) Empty() bool {
	return len(d.Added) == 0 && len(d.Removed) == 0 && len(d.Modified) == 0
}

// NodeModification 描述单个节点的修改内容。
type NodeModification struct {
	NodeID           string            `json:"node_id"`
	LocatorChanges   []LocatorChange   `json:"locator_changes,omitempty"`
	AssertionChanges []AssertionChange `json:"assertion_changes,omitempty"`
	// ArgsChanged 覆盖定位器/断言之外的一切节点字段变化
	// （args/intent/next/控制流字段等），semver 判定时视为行为变化 → 至少 minor。
	ArgsChanged bool `json:"args_changed,omitempty"`
}

// LocatorChangeKind 是定位器变化类型。
type LocatorChangeKind string

const (
	LocatorAdded       LocatorChangeKind = "added"
	LocatorRemoved     LocatorChangeKind = "removed"
	LocatorRankChanged LocatorChangeKind = "rank_changed"
)

// LocatorChange 描述一条定位器变化（以 kind+value 识别同一定位器）。
type LocatorChange struct {
	Change  LocatorChangeKind `json:"change"`
	Kind    LocatorKind       `json:"kind"`
	Value   string            `json:"value"`
	OldRank *float64          `json:"old_rank,omitempty"`
	NewRank *float64          `json:"new_rank,omitempty"`
}

// AssertionChangeKind 是断言变化类型。
type AssertionChangeKind string

const (
	AssertionAdded    AssertionChangeKind = "added"
	AssertionRemoved  AssertionChangeKind = "removed"
	AssertionModified AssertionChangeKind = "modified"
)

// AssertionChange 描述一条断言变化。
type AssertionChange struct {
	Change AssertionChangeKind `json:"change"`
	Kind   AssertionKind       `json:"kind"`
	Expr   string              `json:"expr"`
}

// BumpKind 是 semver 递增档位。
type BumpKind string

const (
	BumpMajor BumpKind = "major"
	BumpMinor BumpKind = "minor"
	BumpPatch BumpKind = "patch"
	BumpNone  BumpKind = "none"
)
