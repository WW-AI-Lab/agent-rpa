package invariants

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// loadBrowserNodeProto 读取契约文件原文。静态检查刻意对 .proto 源文本断言而非
// 生成的 Go 代码：不变量 I-1/I-2 是契约层约束，源文件才是真理源，生成物只是投影。
func loadBrowserNodeProto(t *testing.T) string {
	t.Helper()
	path := filepath.Join(moduleRoot(t), "api", "proto", "browsernode.proto")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读取 %s 失败: %v", path, err)
	}
	return string(data)
}

var rpcNameRe = regexp.MustCompile(`(?m)^\s*rpc\s+(\w+)\s*\(`)

// browserNodeMethods 是蓝图 04 §4 classDiagram 列出的方法集，恰好 14 个，不增不减。
// 该清单即"契约 = 蓝图"不变式的可执行副本（design D1）。
var browserNodeMethods = []string{
	"Capabilities", "LaunchSession", "Navigate", "Snapshot", "Resolve",
	"HumanClick", "HumanType", "HumanScroll", "Extract", "Fetch",
	"Assert", "SaveState", "CloseSession", "SelfCheck",
}

// TestBrowserNodeMethodSetMatchesBlueprint 守护 design D1（任务 6.4）：
// browsernode.proto 的服务方法集必须恰好等于蓝图 04 §4 的 14 个方法。
func TestBrowserNodeMethodSetMatchesBlueprint(t *testing.T) {
	content := loadBrowserNodeProto(t)

	var got []string
	for _, m := range rpcNameRe.FindAllStringSubmatch(content, -1) {
		got = append(got, m[1])
	}

	want := append([]string(nil), browserNodeMethods...)
	sort.Strings(got)
	sort.Strings(want)

	if len(got) != len(want) {
		t.Fatalf("服务方法数量 = %d, want %d\ngot:  %v\nwant: %v", len(got), len(want), got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("服务方法集与蓝图 04 §4 不一致\ngot:  %v\nwant: %v", got, want)
		}
	}
}

// TestBrowserNodeNoBareInteractionMethods 守护 I-2 / design D2（任务 6.2）：
// 契约不得暴露裸 Click/Type/Scroll，只允许 HumanClick/HumanType/HumanScroll。
func TestBrowserNodeNoBareInteractionMethods(t *testing.T) {
	content := loadBrowserNodeProto(t)
	// 匹配以 Click/Type/Scroll 结尾、且前缀不是 Human 的 rpc 方法名。
	bareRe := regexp.MustCompile(`(?m)^\s*rpc\s+(\w*?)(Click|Type|Scroll)\s*\(`)
	for _, m := range bareRe.FindAllStringSubmatch(content, -1) {
		if !strings.HasPrefix(m[1]+m[2], "Human") {
			t.Errorf("契约出现裸交互方法 %q，只允许 Human* 拟人原语（守 I-2）", m[1]+m[2])
		}
	}
}

// TestBrowserNodeNoTrajectoryFields 守护 I-2 / design D4（任务 6.2）：
// 契约不得携带任何轨迹点数组 / 逐帧坐标 / 时序序列——"怎么做"回放时重采样。
// 采用字段名黑名单 + "repeated 时序类字段"双重静态断言。
func TestBrowserNodeNoTrajectoryFields(t *testing.T) {
	content := loadBrowserNodeProto(t)

	// 逐行扫描字段定义（跳过注释行），命中即视为把时序写进了契约。
	banned := []string{
		"trajectory", "waypoint", "keyframe", "frame", "timeline",
		"timing", "timestamps", "delays", "durations", "intervals",
		"mouse_path", "cursor_path", "path_points", "points",
	}
	for i, raw := range strings.Split(content, "\n") {
		line := raw
		if idx := strings.Index(line, "//"); idx >= 0 {
			line = line[:idx] // 去掉注释后再判定，避免误伤说明性文字
		}
		lower := strings.ToLower(line)
		for _, b := range banned {
			if strings.Contains(lower, b) {
				t.Errorf("第 %d 行疑似把轨迹/时序写入契约（命中 %q）：%s", i+1, b, strings.TrimSpace(raw))
			}
		}
	}
}

// TestBehaviorParamsFieldsAreOptional 守护 design D4（任务 6.2）：
// BehaviorParams 仅为采样约束，所有字段必须是 proto3 optional（非 repeated、非必填语义）。
func TestBehaviorParamsFieldsAreOptional(t *testing.T) {
	content := loadBrowserNodeProto(t)

	body := extractMessageBody(t, content, "BehaviorParams")
	if strings.Contains(body, "repeated ") {
		t.Errorf("BehaviorParams 不得含 repeated 字段（会承载序列/时序）：\n%s", body)
	}
	// 逐个字段行断言以 optional 开头（跳过空行、注释、右括号）。
	for _, raw := range strings.Split(body, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "//") || line == "}" {
			continue
		}
		if !strings.HasPrefix(line, "optional ") {
			t.Errorf("BehaviorParams 字段必须为 optional 采样约束：%q", line)
		}
	}
}

// TestTierCoversT0ToT3 守护 design D1（任务 6.4）：Tier 枚举覆盖 T0–T3 四档。
func TestTierCoversT0ToT3(t *testing.T) {
	content := loadBrowserNodeProto(t)
	for _, tier := range []string{"TIER_T0", "TIER_T1", "TIER_T2", "TIER_T3"} {
		if !strings.Contains(content, tier) {
			t.Errorf("Tier 枚举缺少档位 %q", tier)
		}
	}
}

// TestHumanTypeUsesSecretRefOneof 守护 I-5 / design D3（任务 6.2 静态侧）：
// HumanTypeRequest 必须以 oneof 表达 text | secret_ref，凭据以引用传递。
func TestHumanTypeUsesSecretRefOneof(t *testing.T) {
	content := loadBrowserNodeProto(t)
	body := extractMessageBody(t, content, "HumanTypeRequest")
	if !strings.Contains(body, "oneof") {
		t.Errorf("HumanTypeRequest 必须用 oneof 表达文本来源（守 I-5）：\n%s", body)
	}
	if !strings.Contains(body, "secret_ref") {
		t.Errorf("HumanTypeRequest 必须提供 secret_ref 分支（守 I-5）：\n%s", body)
	}
}

// extractMessageBody 返回名为 name 的 message 的花括号内文本（不含嵌套 message
// 的额外处理，本契约中目标 message 无嵌套 message，够用）。
func extractMessageBody(t *testing.T, content, name string) string {
	t.Helper()
	re := regexp.MustCompile(`(?m)^message\s+` + regexp.QuoteMeta(name) + `\s*\{`)
	loc := re.FindStringIndex(content)
	if loc == nil {
		t.Fatalf("未找到 message %s", name)
	}
	rest := content[loc[1]:]
	depth := 1
	for i, r := range rest {
		switch r {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return rest[:i]
			}
		}
	}
	t.Fatalf("message %s 花括号不闭合", name)
	return ""
}
