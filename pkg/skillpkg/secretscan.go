// secretscan.go 导出机密特征扫描 API——mcp-agent-interface 任务 2.5 的
// "单源不复制"要求：工具入参守卫（internal/mcpserver）与技能包 I-5 校验
// 共享同一特征模式。tokenPatterns/passwordKVPattern/credentialKeyWords/
// normalizeFieldName/isPlaceholder 的唯一定义在 invariant_i5.go 与
// invariant_i2.go，本文件只做同包导出包装，纯增量不改既有文件。
package skillpkg

import "strings"

// ScanStringForSecret 检测字符串值中的明文机密特征：常见 token 特征
// （Bearer/JWT/AWS access key/GitHub PAT/OpenAI 风格 key）与
// password=<value> 键值内嵌（值为 ${...}/%vault:...% 占位时豁免）。
// 命中返回触发规则名与 true；返回值刻意不携带命中原文——调用方只用于
// 拒绝决策，被拒明文不得经本 API 回流到任何日志/错误串（I-5）。
func ScanStringForSecret(s string) (rule string, hit bool) {
	for _, p := range tokenPatterns {
		if p.MatchString(s) {
			return ruleTokenPattern, true
		}
	}
	for _, m := range passwordKVPattern.FindAllStringSubmatch(s, -1) {
		if isPlaceholder(m[2]) {
			continue
		}
		return ruleTokenPattern, true
	}
	return "", false
}

// IsCredentialKey 判断字段名是否具有凭据语义：归一化（小写、去 _/-）后
// contains 匹配 credentialKeyWords，与 invariant_i5.go 的 checkCredentialKey
// 同一判据（单源）。
func IsCredentialKey(key string) bool {
	nk := normalizeFieldName(key)
	for _, w := range credentialKeyWords {
		if strings.Contains(nk, w) {
			return true
		}
	}
	return false
}
