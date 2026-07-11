package cognition

import (
	"strings"
	"testing"
)

// TestSanitizeVaultPlaceholderPassthrough：%vault:...% 占位符原样透传、不解析。
func TestSanitizeVaultPlaceholderPassthrough(t *testing.T) {
	s := NewSanitizer(nil)
	mc := &MultimodalContext{
		AXTree:     `textbox "密码" value=%vault:site.password%`,
		DOMExcerpt: `<input type="text" value="%vault:site.token%">`,
		OCR:        []OcrSpan{{Text: "%vault:site.password%", BBox: [4]int{1, 2, 3, 4}}},
	}
	out := s.Sanitize(mc)
	if !strings.Contains(out.AXTree, "%vault:site.password%") {
		t.Errorf("AXTree 中占位符未原样透传: %q", out.AXTree)
	}
	if !strings.Contains(out.DOMExcerpt, "%vault:site.token%") {
		t.Errorf("DOMExcerpt 中占位符未原样透传: %q", out.DOMExcerpt)
	}
	if out.OCR[0].Text != "%vault:site.password%" {
		t.Errorf("OCR 中占位符未原样透传: %q", out.OCR[0].Text)
	}
}

// TestSanitizePasswordInputMasked：password input 的 value 被遮罩（双引号/单引号）。
func TestSanitizePasswordInputMasked(t *testing.T) {
	s := NewSanitizer(nil)
	mc := &MultimodalContext{
		DOMExcerpt: `<div><input type="password" name="pw" value="hunter2"><input type="text" value="alice"></div>`,
		AXTree:     `<INPUT TYPE='password' value='S3cret!'>`,
	}
	out := s.Sanitize(mc)
	if strings.Contains(out.DOMExcerpt, "hunter2") {
		t.Errorf("双引号 password value 未遮罩: %q", out.DOMExcerpt)
	}
	if !strings.Contains(out.DOMExcerpt, `value="***"`) {
		t.Errorf("遮罩形式不符: %q", out.DOMExcerpt)
	}
	if !strings.Contains(out.DOMExcerpt, `value="alice"`) {
		t.Errorf("非密码输入框不应被遮罩: %q", out.DOMExcerpt)
	}
	if strings.Contains(out.AXTree, "S3cret!") {
		t.Errorf("单引号/大写标签 password value 未遮罩: %q", out.AXTree)
	}
	if !strings.Contains(out.AXTree, `value='***'`) {
		t.Errorf("单引号遮罩形式不符: %q", out.AXTree)
	}
}

// TestSanitizeKnownSecretsRemoved：已知机密从 ax_tree/dom_excerpt/ocr 三通道移除。
func TestSanitizeKnownSecretsRemoved(t *testing.T) {
	s := NewSanitizer([]string{"tOpSeCrEt-KEY-9", ""})
	mc := &MultimodalContext{
		ScreenshotArtifact: "artifact://run_1/step3.png",
		AXTree:             `textbox value="tOpSeCrEt-KEY-9"`,
		DOMExcerpt:         `<span>tOpSeCrEt-KEY-9</span>`,
		OCR: []OcrSpan{
			{Text: "prefix tOpSeCrEt-KEY-9 suffix", BBox: [4]int{0, 0, 10, 10}},
			{Text: "clean", BBox: [4]int{5, 5, 1, 1}},
		},
	}
	out := s.Sanitize(mc)
	for name, text := range map[string]string{
		"AXTree": out.AXTree, "DOMExcerpt": out.DOMExcerpt, "OCR[0]": out.OCR[0].Text,
	} {
		if strings.Contains(text, "tOpSeCrEt-KEY-9") {
			t.Errorf("%s 中仍含已知机密: %q", name, text)
		}
		if !strings.Contains(text, "***") {
			t.Errorf("%s 中机密未替换为 ***: %q", name, text)
		}
	}
	if out.OCR[1].Text != "clean" {
		t.Errorf("无机密的 OCR 片段被误改: %q", out.OCR[1].Text)
	}
	if out.ScreenshotArtifact != "artifact://run_1/step3.png" {
		t.Errorf("ScreenshotArtifact 引用不应被改动: %q", out.ScreenshotArtifact)
	}
}

// TestSanitizeNilAndEmpty：nil 输入返回 nil；空通道安全。
func TestSanitizeNilAndEmpty(t *testing.T) {
	s := NewSanitizer([]string{"secret"})
	if out := s.Sanitize(nil); out != nil {
		t.Errorf("nil 输入应返回 nil，got %+v", out)
	}
	out := s.Sanitize(&MultimodalContext{})
	if out == nil || out.AXTree != "" || out.DOMExcerpt != "" || out.OCR != nil {
		t.Errorf("空通道输出异常: %+v", out)
	}
}

// TestSanitizeDoesNotMutateOriginal：必须在副本上操作，原对象（含 OCR 切片）不被修改。
func TestSanitizeDoesNotMutateOriginal(t *testing.T) {
	s := NewSanitizer([]string{"hunter2"})
	mc := &MultimodalContext{
		AXTree:     "value hunter2 here",
		DOMExcerpt: `<input type="password" value="hunter2">`,
		OCR:        []OcrSpan{{Text: "hunter2", BBox: [4]int{1, 1, 1, 1}}},
	}
	out := s.Sanitize(mc)
	if out == mc {
		t.Fatal("Sanitize 返回了原对象而非副本")
	}
	if mc.AXTree != "value hunter2 here" {
		t.Errorf("原 AXTree 被修改: %q", mc.AXTree)
	}
	if mc.DOMExcerpt != `<input type="password" value="hunter2">` {
		t.Errorf("原 DOMExcerpt 被修改: %q", mc.DOMExcerpt)
	}
	if mc.OCR[0].Text != "hunter2" {
		t.Errorf("原 OCR 切片被修改: %q", mc.OCR[0].Text)
	}
}
