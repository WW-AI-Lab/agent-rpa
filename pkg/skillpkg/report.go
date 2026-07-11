package skillpkg

import (
	"fmt"
	"strings"
)

// Category 是校验错误类别（spec：校验器错误报告）。
type Category string

const (
	CategoryStructural  Category = "structural"
	CategorySemantic    Category = "semantic"
	CategoryInvariantI2 Category = "invariant-i2"
	CategoryInvariantI5 Category = "invariant-i5"
)

// Issue 是一条校验错误：JSON Pointer 路径 + 类别 + 人类可读消息。
// Rule 标注触发的具体规则名（尤其 I-5 启发式，便于排查误报，design Risks）。
type Issue struct {
	Path     string   `json:"path"`
	Category Category `json:"category"`
	Message  string   `json:"message"`
	Rule     string   `json:"rule,omitempty"`
}

func (i Issue) String() string {
	if i.Rule != "" {
		return fmt.Sprintf("[%s] %s: %s (rule: %s)", i.Category, i.Path, i.Message, i.Rule)
	}
	return fmt.Sprintf("[%s] %s: %s", i.Category, i.Path, i.Message)
}

// Report 聚合一次校验运行的全部错误（不首错即停）。
type Report struct {
	Issues []Issue `json:"issues"`
}

// Valid 表示包通过全部校验。
func (r *Report) Valid() bool { return len(r.Issues) == 0 }

// Add 追加一条错误。
func (r *Report) Add(path string, cat Category, msg string) {
	r.Issues = append(r.Issues, Issue{Path: path, Category: cat, Message: msg})
}

// AddRule 追加一条带规则名的错误。
func (r *Report) AddRule(path string, cat Category, rule, msg string) {
	r.Issues = append(r.Issues, Issue{Path: path, Category: cat, Message: msg, Rule: rule})
}

// ByCategory 返回指定类别的全部错误。
func (r *Report) ByCategory(cat Category) []Issue {
	var out []Issue
	for _, i := range r.Issues {
		if i.Category == cat {
			out = append(out, i)
		}
	}
	return out
}

func (r *Report) Error() string {
	if r.Valid() {
		return "skill package valid"
	}
	lines := make([]string, 0, len(r.Issues))
	for _, i := range r.Issues {
		lines = append(lines, i.String())
	}
	return fmt.Sprintf("skill package invalid (%d issues):\n%s", len(r.Issues), strings.Join(lines, "\n"))
}
