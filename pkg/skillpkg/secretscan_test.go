package skillpkg

// secretscan.go 导出 API 单测（mcp-agent-interface 任务 2.5）：断言导出
// 包装与 invariant_i5.go 的内部特征模式行为一致（单源不复制）。

import "testing"

func TestScanStringForSecret(t *testing.T) {
	hits := map[string]string{
		"Bearer 特征":       "Authorization: Bearer abcdefghijklmnop1234",
		"JWT 三段式":         "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.dBjftJeZ4CVPmB92K27uhbUJU1p1r_wW1gFWFOEjXk",
		"AWS access key":  "key=AKIAIOSFODNN7EXAMPLE",
		"GitHub PAT":      "ghp_abcdefghijklmnopqrst0123",
		"OpenAI 风格 key":   "sk-abcdefghijklmnop1234",
		"password=<明文>内嵌": "user=alice password=P@ssw0rd123",
	}
	for name, s := range hits {
		t.Run("命中/"+name, func(t *testing.T) {
			rule, hit := ScanStringForSecret(s)
			if !hit {
				t.Fatalf("ScanStringForSecret(%q) 应命中", name)
			}
			if rule == "" {
				t.Error("命中时必须返回触发规则名")
			}
		})
	}

	misses := map[string]string{
		"普通文本":                  "查询 iPhone 15 的价格并加入购物车",
		"URL/SKU 高熵但无 token 特征": "https://example.com/item/SKU-8837-XZ?ref=home",
		"password= 值为 vault 占位": "password=%vault:ecom-x.login%",
		"password= 值为变量":        "password=${inputs.pw}",
		"空串":                    "",
	}
	for name, s := range misses {
		t.Run("放行/"+name, func(t *testing.T) {
			if rule, hit := ScanStringForSecret(s); hit {
				t.Errorf("ScanStringForSecret(%q) 不应命中，got rule=%q", name, rule)
			}
		})
	}
}

func TestIsCredentialKey(t *testing.T) {
	for _, key := range []string{
		"password", "Passwd", "pwd", "secret", "secret_ref", "token",
		"api_key", "API-Key", "credential", "Authorization",
		"access_key", "private-key",
	} {
		if !IsCredentialKey(key) {
			t.Errorf("IsCredentialKey(%q) = false, want true", key)
		}
	}
	for _, key := range []string{
		"query", "site", "username", "skill_ref", "inputs", "domain", "tier",
	} {
		if IsCredentialKey(key) {
			t.Errorf("IsCredentialKey(%q) = true, want false", key)
		}
	}
}
