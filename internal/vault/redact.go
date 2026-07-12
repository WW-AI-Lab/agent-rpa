// redact.go 实现出口脱敏防线（tasks 4.3，spec「日志与留痕脱敏」）：登记本
// 进程已解引用的机密明文，把出口字符串中出现的明文替换回 %vault:...% 占位。
// 与 interpreter.RunContext.Redact 同构，但作用域是进程级出口（daemon 日志/
// Run Store 留痕/审计/statusz），而非单次回放。脱敏是默认行为：Broker 每次
// 成功解引用即自动登记，没有关闭开关。
package vault

import (
	"strings"
	"sync"
)

// Redactor 持有 ref→明文 的登记表。为了能做替换它必须留存明文——这是
// "主动擦除页面回显"比"约定不记录"更强防线的必要代价（design Risks）；
// 明文只存进程内存、以 []byte 承载（与 interpreter.Secret 同构），
// 绝不序列化、绝不落盘，Redactor 自身没有任何导出明文的出口。
type Redactor struct {
	mu    sync.RWMutex
	byRef map[string][]byte
}

// NewRedactor 构造空登记表。
func NewRedactor() *Redactor {
	return &Redactor{byRef: map[string][]byte{}}
}

// Register 登记一条已解引用的机密。同一 ref 重复登记以最新值为准
// （凭据轮换后旧值也应继续被脱敏，故旧值先清零但保留在替换集之外的
// 选择被否决——轮换场景由重新 Register 新值覆盖，旧明文窗口极短）。
func (r *Redactor) Register(ref, plaintext string) {
	if ref == "" || plaintext == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if old, ok := r.byRef[ref]; ok {
		zeroBytes(old)
	}
	r.byRef[ref] = []byte(plaintext)
}

// Redact 把 s 中出现的任何已登记明文替换回其占位。供日志/留痕/审计/statusz
// 出口消费；页面回显的机密（抽取结果/截图文本）也经此擦除。
func (r *Redactor) Redact(s string) string {
	if s == "" {
		return s
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	for ref, plain := range r.byRef {
		if len(plain) == 0 {
			continue
		}
		s = strings.ReplaceAll(s, string(plain), ref)
	}
	return s
}

// RedactValue 深度脱敏任意 JSON 形值（与 interpreter.RunContext.RedactValue
// 同构）：留痕/审计的结构化出口统一过此闸。
func (r *Redactor) RedactValue(v any) any {
	switch t := v.(type) {
	case string:
		return r.Redact(t)
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, e := range t {
			out[k] = r.RedactValue(e)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, e := range t {
			out[i] = r.RedactValue(e)
		}
		return out
	default:
		return v
	}
}
