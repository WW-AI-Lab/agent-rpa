package skillpkg

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// I-5 规则名（design Risks：错误报告带触发规则名，便于排查启发式误报）。
const (
	ruleVaultRefFormat         = "vault-ref-format"
	ruleCredentialKeyPlaintext = "credential-key-plaintext"
	ruleTokenPattern           = "token-pattern"
	ruleCredentialCtxEntropy   = "credential-context-entropy"
)

// 精确占位格式复用 validate_bindings.go 的 vaultRefPattern（与 schema vaultRef 定义一致）。

var (
	// 常见 token 特征（设计 D3 启发式黑名单）。误报边界：必须有明确 token
	// 特征才触发，不做裸高熵扫描——普通高熵商品文本/URL/SKU 不会命中。
	tokenPatterns = []*regexp.Regexp{
		regexp.MustCompile(`\bBearer\s+[A-Za-z0-9_\-.=+/]{16,}`),                     // Bearer <base64ish>
		regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+`), // JWT 三段式
		regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`),                                   // AWS access key
		regexp.MustCompile(`\bghp_[A-Za-z0-9]{20,}\b`),                               // GitHub PAT
		regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{16,}\b`),                              // OpenAI 风格 secret key
	}

	// password=<value> / pwd=<value> 键值对内嵌；值为 ${...}/%vault:...% 时豁免。
	passwordKVPattern = regexp.MustCompile(`(?i)\b(password|passwd|pwd)\s*=\s*(\S+)`)

	// 凭据字段名特征（归一化后 contains 匹配）。
	credentialKeyWords = []string{
		"password", "passwd", "pwd", "secret", "token", "apikey",
		"credential", "authorization", "accesskey", "privatekey",
	}

	// 凭据上下文特征：节点 intent / 定位器 value 命中即认为处于凭据输入语境。
	credentialContextWords = []string{
		"password", "passwd", "pwd", "login", "signin", "sign-in",
		"credential", "auth", "密码", "登录", "登入", "凭据", "口令",
	}
)

// checkInvariantI5 执行机密守护（任务 2.5，设计 D3）：
// %vault:<path>% 格式白名单 + 全文疑似明文机密启发式。
func checkInvariantI5(doc []byte, pkg *SkillPackage, report *Report) {
	var root any
	if err := json.Unmarshal(doc, &root); err != nil {
		// 非法 JSON 已由结构层报告。
		return
	}

	scanI5(root, "", report)

	if pkg != nil {
		checkCredentialContextEntropy(pkg, report)
	}
}

// scanI5 递归扫描全部字符串值与对象 key：
// vault 占位格式、凭据字段名+明文值、token 特征。
func scanI5(v any, path string, report *Report) {
	switch t := v.(type) {
	case string:
		checkVaultFormat(path, t, report)
		checkTokenPatterns(path, t, report)
	case map[string]any:
		for _, k := range sortedKeys(t) {
			childPath := path + "/" + escapePtrToken(k)
			checkCredentialKey(childPath, k, t[k], report)
			scanI5(t[k], childPath, report)
		}
	case []any:
		for i, e := range t {
			scanI5(e, fmt.Sprintf("%s/%d", path, i), report)
		}
	}
}

// checkVaultFormat 校验字符串中每处 "%vault:" 出现都是精确占位格式。
// io.secrets 内元素的格式由结构层（schema vaultRef pattern）负责，此处跳过。
func checkVaultFormat(path, s string, report *Report) {
	if strings.HasPrefix(path, "/io/secrets/") {
		return
	}
	occurrences := allSubstringIndices(s, "%vault:")
	if len(occurrences) == 0 {
		return
	}
	wellFormed := map[int]bool{}
	for _, m := range vaultRefPattern.FindAllStringIndex(s, -1) {
		wellFormed[m[0]] = true
	}
	for _, idx := range occurrences {
		if !wellFormed[idx] {
			report.AddRule(path, CategoryInvariantI5, ruleVaultRefFormat,
				fmt.Sprintf("机密引用格式非法（位于字符串偏移 %d）：必须精确匹配 %%vault:<path>%%", idx))
		}
	}
}

// checkTokenPatterns 检测字符串值中的常见明文 token 特征与 password=<value> 内嵌。
func checkTokenPatterns(path, s string, report *Report) {
	for _, p := range tokenPatterns {
		if m := p.FindString(s); m != "" {
			report.AddRule(path, CategoryInvariantI5, ruleTokenPattern,
				fmt.Sprintf("字符串值匹配明文凭据特征 %q，违反 I-5（机密只能以 %%vault:...%% 占位出现）", truncateForMessage(m)))
		}
	}
	for _, m := range passwordKVPattern.FindAllStringSubmatch(s, -1) {
		if isPlaceholder(m[2]) {
			continue
		}
		report.AddRule(path, CategoryInvariantI5, ruleTokenPattern,
			fmt.Sprintf("字符串值内嵌 %s=<明文值>，违反 I-5（机密只能以 %%vault:...%% 占位出现）", strings.ToLower(m[1])))
	}
}

// checkCredentialKey 检测凭据字段名对应的非空明文值（既非 ${...} 也非 %vault:...%）。
func checkCredentialKey(path, key string, value any, report *Report) {
	s, ok := value.(string)
	if !ok || s == "" || isPlaceholder(s) {
		return
	}
	nk := normalizeFieldName(key)
	for _, w := range credentialKeyWords {
		if strings.Contains(nk, w) {
			report.AddRule(path, CategoryInvariantI5, ruleCredentialKeyPlaintext,
				fmt.Sprintf("凭据字段 %q 的值为非空明文，违反 I-5：必须使用 %%vault:<path>%% 占位或 ${...} 变量", key))
			return
		}
	}
}

// checkCredentialContextEntropy 检测"凭据上下文 + 高熵明文字面量"组合：
// 节点 intent 或定位器 value 命中凭据特征，且 args.text 是高熵明文（非变量/占位）。
// 只在凭据上下文中做熵判定，不裸扫全文——普通高熵商品文本不会被误拒（设计 Risks）。
func checkCredentialContextEntropy(pkg *SkillPackage, report *Report) {
	for _, id := range sortedNodeIDs(pkg.ActionGraph.Nodes) {
		n := pkg.ActionGraph.Nodes[id]
		if n.Args == nil || n.Args.Text == nil {
			continue
		}
		text := *n.Args.Text
		if text == "" || strings.Contains(text, "${") || strings.Contains(text, "%vault:") {
			continue
		}
		if !hasCredentialContext(n) {
			continue
		}
		if looksHighEntropy(text) {
			report.AddRule("/action_graph/nodes/"+escapePtrToken(id)+"/args/text",
				CategoryInvariantI5, ruleCredentialCtxEntropy,
				fmt.Sprintf("节点 %q 处于凭据输入语境（intent/定位器含凭据特征），args.text 为高熵明文字面量，疑似明文密码，违反 I-5", id))
		}
	}
}

func hasCredentialContext(n Node) bool {
	var ctx []string
	ctx = append(ctx, n.Intent)
	for _, loc := range n.TargetLocators {
		ctx = append(ctx, loc.Value, loc.Scope)
	}
	for _, s := range ctx {
		ls := strings.ToLower(s)
		for _, w := range credentialContextWords {
			if strings.Contains(ls, w) {
				return true
			}
		}
	}
	return false
}

// looksHighEntropy 判断字符串是否像密码类高熵字面量：
// 长度 ≥8 且命中 ≥3 种字符类别（大写/小写/数字/符号）。
func looksHighEntropy(s string) bool {
	if len(s) < 8 {
		return false
	}
	var upper, lower, digit, symbol bool
	for _, r := range s {
		switch {
		case r >= 'A' && r <= 'Z':
			upper = true
		case r >= 'a' && r <= 'z':
			lower = true
		case r >= '0' && r <= '9':
			digit = true
		default:
			symbol = true
		}
	}
	classes := 0
	for _, b := range []bool{upper, lower, digit, symbol} {
		if b {
			classes++
		}
	}
	return classes >= 3
}

// isPlaceholder 判断值是否为变量引用或 vault 占位（含即豁免明文判定）。
func isPlaceholder(s string) bool {
	return strings.Contains(s, "${") || strings.Contains(s, "%vault:")
}

func allSubstringIndices(s, sub string) []int {
	var out []int
	for start := 0; ; {
		i := strings.Index(s[start:], sub)
		if i < 0 {
			return out
		}
		out = append(out, start+i)
		start += i + 1
	}
}

func truncateForMessage(s string) string {
	// 报告里不完整回显疑似机密：截断避免报告本身泄漏（I-5 纵深）。
	const max = 12
	if len(s) <= max {
		return s
	}
	return s[:max] + "..."
}
