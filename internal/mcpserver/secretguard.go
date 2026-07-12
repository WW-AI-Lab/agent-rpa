// secretguard.go 实现工具入参机密守卫（mcp-agent-interface 任务 2.5，spec
// 「工具入参机密守卫（I-5）」）：凭据语义参数位置只受理 %vault:...% 占位，
// 全入参机密扫描复用 pkg/skillpkg I-5 守护的特征模式（单源不复制），检出
// 疑似明文机密拒绝调用并指明参数路径；被拒入参不落任何日志/留痕。
package mcpserver

import (
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/WW-AI-Lab/Agent-RPA/internal/agenttools"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// wholeVaultRefPattern 是"值整体是一个合法占位"的判据：strings.Contains
// 只能证明出现过 "%vault:" 片段，不排除占位外拖带明文（如 "P@ss %vault:x%"），
// 受理必须整串精确匹配。
var wholeVaultRefPattern = regexp.MustCompile(`^%vault:[^%\s]+%$`)

// guardToolArgs 扫描一次工具调用的全部入参。返回非 nil 表示检出疑似明文
// 机密：调用被拒，信封 Param 指明参数路径，Message 不回显被拒值本身（I-5：
// 被拒明文不落任何日志/留痕/错误串）。
func guardToolArgs(tool string, args map[string]any) *agenttools.ToolError {
	return scanArgValue("", args)
}

// scanArgValue 递归遍历 map/slice/string（JSON 解码后的全部容器形态），
// path 为 RFC 6901 风格 JSON 路径（如 /inputs/password）。
func scanArgValue(path string, v any) *agenttools.ToolError {
	switch t := v.(type) {
	case map[string]any:
		// 排序遍历：多处违规时报告路径确定，便于调用方修复与测试断言。
		keys := make([]string, 0, len(t))
		for k := range t {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			childPath := path + "/" + escapePathToken(k)
			if s, ok := t[k].(string); ok {
				if verr := checkString(childPath, k, s); verr != nil {
					return verr
				}
				continue
			}
			if verr := scanArgValue(childPath, t[k]); verr != nil {
				return verr
			}
		}
	case []any:
		for i, e := range t {
			childPath := path + "/" + strconv.Itoa(i)
			if s, ok := e.(string); ok {
				// 数组元素无字段名，只做特征扫描（凭据键语义在其父 key 上）。
				if verr := checkString(childPath, "", s); verr != nil {
					return verr
				}
				continue
			}
			if verr := scanArgValue(childPath, e); verr != nil {
				return verr
			}
		}
	}
	return nil
}

// checkString 对单个字符串值执行守卫判定：
//
//	d) 值整体是合法 %vault:...% 占位 → 受理；
//	a) key 具凭据语义且值为非空字符串（非整体占位）→ 拒绝；
//	b) 任意字符串值命中明文机密特征 → 拒绝。
func checkString(path, key, s string) *agenttools.ToolError {
	if wholeVaultRefPattern.MatchString(s) {
		return nil
	}
	if key != "" && s != "" && skillpkg.IsCredentialKey(key) {
		return rejectSecret(path)
	}
	if _, hit := skillpkg.ScanStringForSecret(s); hit {
		return rejectSecret(path)
	}
	return nil
}

// rejectSecret 构造拒绝信封：Message/Param 只含参数路径与指引文案，
// MUST NOT 回显被拒值本身。
func rejectSecret(path string) *agenttools.ToolError {
	return &agenttools.ToolError{
		Code:    agenttools.CodeSecretRejected,
		Param:   path,
		Message: "参数疑似携带明文机密，机密只能以 %vault:<path>% 占位传入",
	}
}

// escapePathToken 做 RFC 6901 转义（~ → ~0、/ → ~1），保证含分隔符的
// 字段名产出的路径无歧义。
func escapePathToken(tok string) string {
	tok = strings.ReplaceAll(tok, "~", "~0")
	return strings.ReplaceAll(tok, "/", "~1")
}
