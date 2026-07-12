// columns.go 实现列模型派生（tasks 1.2，spec parameter-template「模板列派生
// （io.inputs 唯一来源）」）：skillpkg.IO.Inputs → 列定义。列模型是模板
// 生成/导入校验/漂移检测/重试模板的单一共享核心（design「Quality
// Attributes」），格式编解码器（CSV/XLSX/JSON）各为其上叠加。
//
// 类型集合与 skillpkg 单源：Column.Type 逐字取 InputSpec.Type（schema 已在
// registry 入库时强制枚举 string|int|number|bool|array|object），本包不
// 另立类型体系。枚举/范围约束从 InputSpec.Desc 的约定式标注确定性派生
// （M0 契约未给结构化约束字段，desc 是 spec 指定的派生来源之一）：
//   - `enum=a|b|c`   → 枚举取值集合（| 分隔）
//   - `range=1..50`  → 数值范围（端点可省略一侧）
package batch

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// Column 是一个模板列定义。输入列名 MUST 与 io.inputs 变量名逐字一致
// （稳定键）；Identity 标记 _identity 身份别名列（I-5，不是 io 派生列）。
type Column struct {
	Name     string   `json:"name"`
	Type     string   `json:"type"`
	Required bool     `json:"required"`
	Default  any      `json:"default,omitempty"`
	Desc     string   `json:"-"`
	Enum     []string `json:"enum,omitempty"`
	Min      *float64 `json:"min,omitempty"`
	Max      *float64 `json:"max,omitempty"`
	Identity bool     `json:"identity,omitempty"`
}

// ColumnSet 是一个技能 published 版本派生出的完整列模型 + 确定性指纹。
type ColumnSet struct {
	SkillRef string
	// Version 是派生依据的 published 版本号。
	Version string
	// Columns 顺序确定：io.inputs 列按名称字典序，_identity 列（如有）恒在末尾。
	Columns []Column
	// Fingerprint 是列 schema 的确定性摘要（漂移检测锚点，design D6）。
	Fingerprint string
}

// InputColumns 返回全部 io 派生输入列（不含 _identity）。
func (cs *ColumnSet) InputColumns() []Column {
	out := make([]Column, 0, len(cs.Columns))
	for _, c := range cs.Columns {
		if !c.Identity {
			out = append(out, c)
		}
	}
	return out
}

// Column 按列名查找；不存在返回 nil。
func (cs *ColumnSet) Column(name string) *Column {
	for i := range cs.Columns {
		if cs.Columns[i].Name == name {
			return &cs.Columns[i]
		}
	}
	return nil
}

// HasIdentity 报告列模型是否含 _identity 身份别名列（io.secrets 非空判定）。
func (cs *ColumnSet) HasIdentity() bool {
	for _, c := range cs.Columns {
		if c.Identity {
			return true
		}
	}
	return false
}

// DeriveColumns 对技能当前 published 版本派生列模型。技能不存在、无
// published 版本（仅 draft/trialing/deprecated）时返回 *NotPublishedError
// 拒绝生成；output_schema 不产生输入列。
func DeriveColumns(ctx context.Context, reader SkillReader, skillRef string) (*ColumnSet, error) {
	ver, err := ResolvePublished(ctx, reader, skillRef)
	if err != nil {
		return nil, err
	}
	pkg, err := skillpkg.Parse(ver.Document)
	if err != nil {
		return nil, fmt.Errorf("batch: 解析技能文档 %s@%s: %w", skillRef, ver.Version, err)
	}
	return DeriveColumnsFromPackage(pkg, ver.Version), nil
}

// DeriveColumnsFromPackage 从已解析技能包派生列模型（版本解析已在外部完成）。
func DeriveColumnsFromPackage(pkg *skillpkg.SkillPackage, version string) *ColumnSet {
	names := make([]string, 0, len(pkg.IO.Inputs))
	for name := range pkg.IO.Inputs {
		names = append(names, name)
	}
	sort.Strings(names)

	cols := make([]Column, 0, len(names)+1)
	for _, name := range names {
		spec := pkg.IO.Inputs[name]
		col := Column{
			Name:     name,
			Type:     spec.Type,
			Required: spec.Required,
			Default:  spec.Default,
			Desc:     spec.Desc,
		}
		col.Enum, col.Min, col.Max = parseConstraints(spec.Desc)
		cols = append(cols, col)
	}
	// io.secrets 非空 → _identity 身份别名列（I-5）：不生成任何机密列，
	// 别名指向 Vault 身份资产（别名即 Vault key 最小语义，design Open
	// Questions）；io.secrets 为空的技能不出该列。
	if len(pkg.IO.Secrets) > 0 {
		cols = append(cols, Column{
			Name: ColIdentity,
			Type: "string",
			Desc: "Vault 身份别名（指向 Vault 中的账户/凭据资产，非机密明文；留空取批次身份池）",

			Identity: true,
		})
	}
	return &ColumnSet{
		SkillRef:    pkg.Manifest.SkillRef,
		Version:     version,
		Columns:     cols,
		Fingerprint: fingerprint(cols),
	}
}

// ResolvePublished 解析技能当前 published 版本（semver 最大者；registry
// ListVersions 已按 semver 升序）。技能不存在（空版本列表）或无 published
// 版本返回 *NotPublishedError；存储层错误原样传播。
func ResolvePublished(ctx context.Context, reader SkillReader, skillRef string) (*skillVersionRef, error) {
	vers, err := reader.ListVersions(ctx, skillRef)
	if err != nil {
		return nil, fmt.Errorf("batch: 读取技能版本 %s: %w", skillRef, err)
	}
	for i := len(vers) - 1; i >= 0; i-- {
		if vers[i].Status == skillpkg.StatusPublished {
			return &skillVersionRef{Version: vers[i].Version, Document: vers[i].Document}, nil
		}
	}
	var statuses []string
	for _, v := range vers {
		statuses = append(statuses, string(v.Status))
	}
	return nil, &NotPublishedError{SkillRef: skillRef, Statuses: statuses}
}

// skillVersionRef 是版本解析结果的最小载荷。
type skillVersionRef struct {
	Version  string
	Document []byte
}

// fingerprint 计算列 schema 的确定性摘要：只覆盖语义字段（名称/类型/必填/
// 默认/枚举/范围/identity），desc 纯文档性变化不触发"模板过期"。
func fingerprint(cols []Column) string {
	raw, err := json.Marshal(cols)
	if err != nil {
		// Column 全部字段可序列化，此处失败意味着类型演进破坏了约定。
		panic(fmt.Sprintf("batch: 列模型指纹序列化失败: %v", err))
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// Rule 渲染该列的规则注释片段（模板 `#` 注释行与错误报告同构消费）：
// 形如 string(required)、int(default=10,range=1..50)、string(enum=a|b|c)。
func (c Column) Rule() string {
	var parts []string
	if c.Identity {
		parts = append(parts, "vault identity alias")
	} else if c.Required {
		parts = append(parts, "required")
	} else {
		parts = append(parts, "optional")
	}
	if c.Default != nil {
		parts = append(parts, fmt.Sprintf("default=%v", c.Default))
	}
	if len(c.Enum) > 0 {
		parts = append(parts, "enum="+strings.Join(c.Enum, "|"))
	}
	if c.Min != nil || c.Max != nil {
		parts = append(parts, "range="+rangeLabel(c.Min, c.Max))
	}
	return fmt.Sprintf("%s(%s)", c.Type, strings.Join(parts, ","))
}

func rangeLabel(min, max *float64) string {
	f := func(p *float64) string {
		if p == nil {
			return ""
		}
		return strconv.FormatFloat(*p, 'f', -1, 64)
	}
	return f(min) + ".." + f(max)
}

var (
	enumPattern  = regexp.MustCompile(`enum=([^\s;，。]+)`)
	rangePattern = regexp.MustCompile(`range=(-?\d+(?:\.\d+)?)?\.\.(-?\d+(?:\.\d+)?)?`)
)

// parseConstraints 从 desc 的约定式标注确定性派生枚举/范围约束。
func parseConstraints(desc string) (enum []string, min, max *float64) {
	if m := enumPattern.FindStringSubmatch(desc); m != nil {
		for _, v := range strings.Split(m[1], "|") {
			if v = strings.TrimSpace(v); v != "" {
				enum = append(enum, v)
			}
		}
	}
	if m := rangePattern.FindStringSubmatch(desc); m != nil {
		if m[1] != "" {
			if v, err := strconv.ParseFloat(m[1], 64); err == nil {
				min = &v
			}
		}
		if m[2] != "" {
			if v, err := strconv.ParseFloat(m[2], 64); err == nil {
				max = &v
			}
		}
	}
	return enum, min, max
}

// Diff 报告 imported 列集合相对当前列模型的不兼容差异（design D6 漂移
// 检测的共享判定核）；兼容返回 nil。imported 列 Type 为空表示来源无类型
// 信息（CSV 表头对照退化路径），跳过类型/约束比较、由逐列校验兜底。
func (cs *ColumnSet) Diff(imported []Column) *DriftError {
	drift := &DriftError{SkillRef: cs.SkillRef}
	byName := make(map[string]Column, len(imported))
	for _, c := range imported {
		byName[c.Name] = c
	}
	for _, cur := range cs.Columns {
		got, ok := byName[cur.Name]
		if !ok {
			if cur.Required {
				drift.MissingRequired = append(drift.MissingRequired, cur.Name)
			}
			// 可选列缺失兼容：导入按 default 填充。
			continue
		}
		if got.Type != "" && got.Type != cur.Type {
			drift.TypeChanged = append(drift.TypeChanged,
				fmt.Sprintf("%s: %s -> %s", cur.Name, got.Type, cur.Type))
			continue
		}
		if got.Type != "" && !constraintsEqual(got, cur) {
			drift.ConstraintChanged = append(drift.ConstraintChanged, cur.Name)
		}
	}
	for _, c := range imported {
		if cs.Column(c.Name) == nil && !ReservedColumns[c.Name] {
			drift.Removed = append(drift.Removed, c.Name)
		}
	}
	if drift.Empty() {
		return nil
	}
	return drift
}

func constraintsEqual(a, b Column) bool {
	if len(a.Enum) != len(b.Enum) {
		return false
	}
	for i := range a.Enum {
		if a.Enum[i] != b.Enum[i] {
			return false
		}
	}
	return floatPtrEqual(a.Min, b.Min) && floatPtrEqual(a.Max, b.Max)
}

func floatPtrEqual(a, b *float64) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}
