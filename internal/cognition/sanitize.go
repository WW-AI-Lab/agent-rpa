// sanitize.go 实现 Sanitizer（port.go 冻结接口）：信封交给适配器前的
// 上下文脱敏。规则集中在 Port 层而非各适配器（I-5）——脱敏是底座对外
// 承诺，不能依赖厂商适配器自觉。三条规则：
//  1. %vault:...% 占位符原样透传、绝不解析为明文；
//  2. 凭据输入框（type="password"）的 value 在文本通道中遮罩；
//  3. 已知机密明文值不得进入任何文本通道（ax_tree/dom_excerpt/ocr）。
//
// ScreenshotArtifact 是 artifact 引用而非明文内容，原样保留。
package cognition

import (
	"regexp"
	"strings"
)

const maskedValue = "***"

// passwordInputRe 匹配 type="password"（或单引号）的 input 标签整体，
// 供二次处理其中的 value 属性。启发式基于序列化 DOM/AX 文本，不追求
// 完整 HTML 解析：文本通道本就是摘录，宁可多遮不可漏遮。
var passwordInputRe = regexp.MustCompile(`(?is)<input\b[^>]*type\s*=\s*(?:"password"|'password')[^>]*>`)

// valueAttrRe 匹配 input 标签内的 value="..." / value='...' 属性。
var valueAttrRe = regexp.MustCompile(`(?is)(value\s*=\s*)("[^"]*"|'[^']*')`)

// sanitizer 持有已知机密明文列表（未来来自 Vault 集成，可为空）。
type sanitizer struct {
	knownSecrets []string
}

var _ Sanitizer = (*sanitizer)(nil)

// NewSanitizer 创建脱敏器。knownSecrets 是已知机密明文值列表；
// 空串条目被忽略（否则会把整个文本替换坏）。
func NewSanitizer(knownSecrets []string) Sanitizer {
	s := &sanitizer{}
	for _, sec := range knownSecrets {
		if sec != "" {
			s.knownSecrets = append(s.knownSecrets, sec)
		}
	}
	return s
}

// Sanitize 在副本上应用全部规则；原对象（含 OCR 切片）不被修改。
// %vault:...% 占位符不匹配任何规则的"解析"动作，天然原样透传。
func (s *sanitizer) Sanitize(mc *MultimodalContext) *MultimodalContext {
	if mc == nil {
		return nil
	}
	out := &MultimodalContext{
		ScreenshotArtifact: mc.ScreenshotArtifact,
		AXTree:             s.sanitizeText(mc.AXTree),
		DOMExcerpt:         s.sanitizeText(mc.DOMExcerpt),
	}
	if mc.Candidates != nil {
		// Candidates.Name 与 ax_tree 同源（AX accessible name），页面回显
		// 的机密同样会出现在这里——候选通道也是文本通道（I-5，
		// self-heal-tiered 实施期发现的遮罩缺口）。
		out.Candidates = make([]Candidate, len(mc.Candidates))
		for i, c := range mc.Candidates {
			c.Name = s.maskSecrets(c.Name)
			out.Candidates[i] = c
		}
	}
	if mc.OCR != nil {
		out.OCR = make([]OcrSpan, len(mc.OCR))
		for i, span := range mc.OCR {
			out.OCR[i] = OcrSpan{Text: s.maskSecrets(span.Text), BBox: span.BBox}
		}
	}
	return out
}

func (s *sanitizer) sanitizeText(text string) string {
	return s.maskSecrets(maskPasswordValues(text))
}

// maskPasswordValues 把密码输入框的 value 属性内容替换为 ***。
func maskPasswordValues(text string) string {
	if text == "" {
		return text
	}
	return passwordInputRe.ReplaceAllStringFunc(text, func(tag string) string {
		return valueAttrRe.ReplaceAllStringFunc(tag, func(attr string) string {
			m := valueAttrRe.FindStringSubmatch(attr)
			quote := m[2][:1]
			return m[1] + quote + maskedValue + quote
		})
	})
}

// maskSecrets 把已知机密明文替换为 ***。
func (s *sanitizer) maskSecrets(text string) string {
	if text == "" {
		return text
	}
	for _, sec := range s.knownSecrets {
		text = strings.ReplaceAll(text, sec, maskedValue)
	}
	return text
}
