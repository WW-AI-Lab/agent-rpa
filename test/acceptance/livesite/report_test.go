package livesite

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type reportItem struct {
	Name   string
	Class  resultClass
	Detail string
}

type liveSiteReport struct {
	StartedAt     time.Time
	ToolSurfaces  string
	DriverTier    string
	RealChrome    bool
	ChromeVersion string
	Targets       []string
	Items         []reportItem
}

func newLiveSiteReport() *liveSiteReport {
	return &liveSiteReport{
		StartedAt:    time.Now().UTC(),
		ToolSurfaces: "REST /api/tools（主链）+ MCP /mcp（smoke）+ Web API /api/v1（取证）",
		DriverTier:   "T2 / driver-cdp",
	}
}

func (r *liveSiteReport) add(name string, class resultClass, detail string) {
	r.Items = append(r.Items, reportItem{Name: name, Class: class, Detail: detail})
}

func (r *liveSiteReport) hasPass(name string) bool {
	for _, item := range r.Items {
		if item.Name == name && item.Class == classPass {
			return true
		}
	}
	return false
}

func (r *liveSiteReport) write(t *testing.T) {
	t.Helper()
	path := os.Getenv("PRAXIS_LIVESITE_REPORT")
	if path == "" {
		temporary, err := os.CreateTemp("", "praxis-live-site-acceptance-*.md")
		if err != nil {
			t.Errorf("创建临时验收报告: %v", err)
			return
		}
		path = temporary.Name()
		if err := temporary.Close(); err != nil {
			t.Errorf("关闭临时验收报告: %v", err)
			return
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Errorf("创建验收报告目录: %v", err)
		return
	}
	if err := os.WriteFile(path, []byte(r.markdown()), 0o644); err != nil {
		t.Errorf("写验收报告 %s: %v", path, err)
		return
	}
	t.Logf("live-site 验收报告: %s", path)
}

func (r *liveSiteReport) markdown() string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Agent-RPA 真实站点验收报告\n\n")
	fmt.Fprintf(&b, "- 开始时间（UTC）：`%s`\n", r.StartedAt.Format(time.RFC3339))
	fmt.Fprintf(&b, "- 工具面：%s\n", r.ToolSurfaces)
	fmt.Fprintf(&b, "- Driver 档位：`%s`\n", r.DriverTier)
	fmt.Fprintf(&b, "- 真实 Chrome：`%t`\n", r.RealChrome)
	if r.ChromeVersion != "" {
		fmt.Fprintf(&b, "- Chrome 版本：`%s`\n", markdownCell(r.ChromeVersion))
	}
	if len(r.Targets) > 0 {
		fmt.Fprintf(&b, "- 目标站点：`%s`\n", markdownCell(strings.Join(r.Targets, "`, `")))
	}
	b.WriteString("\n## 验收项\n\n| 验收项 | 结论 | 证据/原因 |\n|---|---|---|\n")
	for _, item := range r.Items {
		fmt.Fprintf(&b, "| %s | `%s` | %s |\n", markdownCell(item.Name), item.Class, markdownCell(item.Detail))
	}
	b.WriteString("\n## 口径说明\n\n")
	b.WriteString("- `pass` 仅表示对应断言实际执行并通过。\n")
	b.WriteString("- `environment-skip` 与 `blocked-by-dependency` 均不是通过；原因已在表中记录。\n")
	b.WriteString("- 本套件只访问免登录公开页面，不尝试绕过登录、人机挑战或站点风控。\n")
	b.WriteString("- 只有报告同时标明真实 Chrome、T2 driver-cdp 且主链断言为 `pass`，才可作为真实站点验收证据。\n")
	return b.String()
}

func markdownCell(value string) string {
	value = strings.ReplaceAll(value, "|", "\\|")
	value = strings.ReplaceAll(value, "\r", " ")
	return strings.ReplaceAll(value, "\n", "<br>")
}

func TestReportDoesNotPromoteSkippedOrBlockedItems(t *testing.T) {
	r := newLiveSiteReport()
	r.add("站点预探测", classEnvironmentSkip, "challenge")
	r.add("真实驱动", classBlockedByDependency, "driver disabled")
	got := r.markdown()
	if strings.Contains(got, "| 站点预探测 | `pass` |") || strings.Contains(got, "| 真实驱动 | `pass` |") {
		t.Fatalf("报告意外把 skip/blocked 提升为 pass:\n%s", got)
	}
	for _, want := range []string{"`environment-skip`", "`blocked-by-dependency`", "均不是通过"} {
		if !strings.Contains(got, want) {
			t.Fatalf("报告缺少诚实口径 %q:\n%s", want, got)
		}
	}
}

func TestReportHasPassRequiresExactPassedItem(t *testing.T) {
	r := newLiveSiteReport()
	r.add("books-to-scrape main chain", classEnvironmentSkip, "guardrail")
	if r.hasPass("books-to-scrape main chain") {
		t.Fatal("environment-skip 不得满足必过主链")
	}
	r.add("books-to-scrape main chain", classPass, "real Chrome")
	if !r.hasPass("books-to-scrape main chain") {
		t.Fatal("实际 pass 应满足必过主链")
	}
}
