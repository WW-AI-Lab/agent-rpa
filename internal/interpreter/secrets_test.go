// secrets_test.go 单测 spec「入口变量绑定与 Vault 解引用」的机密纪律（I-5，
// tasks 2.3）：解引用只驻运行内存、一切格式化/序列化出口只见 %vault:...%
// 占位、Close 清零、明文不过传输边界、解引用失败的错误不含明文。
package interpreter

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

const (
	testSecretRef   = "%vault:ecom-x.login%"
	testSecretPlain = "hunter2-plaintext"
)

// newSecretEngine 构造带 VaultResolver 的最小 engine 并完成入口解引用。
func newSecretEngine(t *testing.T, vault VaultResolver, refs []string) *engine {
	t.Helper()
	e := &engine{
		ip:  NewInterpreter(NewPlaceholderSynthesizer(1), WithVaultResolver(vault)),
		pkg: &skillpkg.SkillPackage{IO: skillpkg.IO{Secrets: refs}},
		rc:  newRunContext(nil),
	}
	if err := e.derefSecrets(context.Background()); err != nil {
		t.Fatalf("derefSecrets 不应报错：%v", err)
	}
	return e
}

func TestSecretDerefStaysInMemoryWithPlaceholderOutlets(t *testing.T) {
	e := newSecretEngine(t, fakeVault{testSecretRef: testSecretPlain}, []string{testSecretRef})

	sec, ok := e.rc.SecretByRef(testSecretRef)
	if !ok {
		t.Fatalf("derefSecrets 后 SecretByRef(%q) 应命中", testSecretRef)
	}
	if sec.Ref() != testSecretRef {
		t.Fatalf("Ref() = %q，期望占位 %q", sec.Ref(), testSecretRef)
	}
	if sec.Reveal() != testSecretPlain {
		t.Fatalf("Reveal() = %q，期望明文（仅运行内存可见）", sec.Reveal())
	}

	// 所有格式化/序列化出口只见占位（I-5 防线：日志中间件意外记录也不泄漏）。
	outlets := map[string]string{
		"String":       sec.String(),
		"GoString":     sec.GoString(),
		"fmt %v 指针":    fmt.Sprintf("%v", sec),
		"fmt %s 指针":    fmt.Sprintf("%s", sec),
		"fmt %#v 指针":   fmt.Sprintf("%#v", sec),
		"fmt %v 解引用值":  fmt.Sprintf("%v", *sec),
		"fmt %s 解引用值":  fmt.Sprintf("%s", *sec),
		"fmt %#v 解引用值": fmt.Sprintf("%#v", *sec),
	}
	for name, out := range outlets {
		if strings.Contains(out, testSecretPlain) {
			t.Fatalf("%s 泄漏明文：%q", name, out)
		}
		if !strings.Contains(out, testSecretRef) {
			t.Fatalf("%s 应输出占位 %q，实际：%q", name, testSecretRef, out)
		}
	}

	for name, v := range map[string]any{
		"直接序列化": sec,
		"嵌套序列化": map[string]any{"cred": sec},
	} {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatalf("MarshalJSON（%s）不应报错：%v", name, err)
		}
		if strings.Contains(string(b), testSecretPlain) {
			t.Fatalf("MarshalJSON（%s）泄漏明文：%s", name, b)
		}
		if !strings.Contains(string(b), testSecretRef) {
			t.Fatalf("MarshalJSON（%s）应只见占位，实际：%s", name, b)
		}
	}
}

func TestSecretMemoryZeroedOnRunContextClose(t *testing.T) {
	e := newSecretEngine(t, fakeVault{testSecretRef: testSecretPlain}, []string{testSecretRef})
	sec, _ := e.rc.SecretByRef(testSecretRef)
	buf := sec.value // Close 前持有底层字节，验证是物理清零而非仅丢引用

	e.rc.Close()

	for i, b := range buf {
		if b != 0 {
			t.Fatalf("Close 后机密字节 buf[%d]=%d 未清零", i, b)
		}
	}
	if got := sec.Reveal(); got != "" {
		t.Fatalf("Close 后 Reveal() = %q，期望空", got)
	}
	if _, ok := e.rc.SecretByRef(testSecretRef); ok {
		t.Fatalf("Close 后 SecretByRef 不应再命中")
	}
	e.rc.Close() // 幂等：二次 Close 不 panic
}

func TestSecretRedactionReplacesPlaintextWithPlaceholder(t *testing.T) {
	e := newSecretEngine(t, fakeVault{testSecretRef: testSecretPlain}, []string{testSecretRef})

	t.Run("Redact替换全部明文出现", func(t *testing.T) {
		in := "登录 " + testSecretPlain + " 成功，回显 " + testSecretPlain
		got := e.rc.Redact(in)
		if strings.Contains(got, testSecretPlain) {
			t.Fatalf("Redact 后仍含明文：%q", got)
		}
		want := "登录 " + testSecretRef + " 成功，回显 " + testSecretRef
		if got != want {
			t.Fatalf("Redact = %q，期望 %q", got, want)
		}
	})

	t.Run("RedactValue深度脱敏map与slice", func(t *testing.T) {
		in := map[string]any{
			"note": "密码是 " + testSecretPlain,
			"list": []any{
				testSecretPlain,
				map[string]any{"echo": testSecretPlain, "n": json.Number("1")},
			},
			"count": 3,
		}
		got, ok := e.rc.RedactValue(in).(map[string]any)
		if !ok {
			t.Fatalf("RedactValue 应保持 map 结构")
		}
		b, _ := json.Marshal(got)
		if strings.Contains(string(b), testSecretPlain) {
			t.Fatalf("RedactValue 后仍含明文：%s", b)
		}
		list := got["list"].([]any)
		if list[0] != testSecretRef {
			t.Fatalf("slice 元素应脱敏为占位，实际：%#v", list[0])
		}
		inner := list[1].(map[string]any)
		if inner["echo"] != testSecretRef {
			t.Fatalf("嵌套 map 值应脱敏为占位，实际：%#v", inner["echo"])
		}
		if got["count"] != 3 || inner["n"] != json.Number("1") {
			t.Fatalf("非字符串值应原样保留，实际：count=%#v n=%#v", got["count"], inner["n"])
		}
	})
}

func TestSecretRefCrossesTransportAsOneofBranch(t *testing.T) {
	fc := newFakeClient()
	synth := NewPlaceholderSynthesizer(1)
	target := Target{Session: testSession(), Page: testPage(), Element: &browsernode.ElementRef{Id: 7}}

	err := synth.Perform(context.Background(), fc, target, Action{
		Type:      skillpkg.NodeTypeText,
		Intent:    "输入登录密码",
		SecretRef: testSecretRef,
	})
	if err != nil {
		t.Fatalf("Perform 不应报错：%v", err)
	}
	if len(fc.typeReqs) != 1 {
		t.Fatalf("期望 1 次 HumanType，实际 %d 次", len(fc.typeReqs))
	}
	req := fc.typeReqs[0]
	if _, ok := req.GetTextSource().(*browsernode.HumanTypeRequest_SecretRef); !ok {
		t.Fatalf("TextSource 应为 oneof 的 secret_ref 分支，实际：%T", req.GetTextSource())
	}
	if got := req.GetSecretRef(); got != testSecretRef {
		t.Fatalf("secret_ref = %q，期望占位 %q", got, testSecretRef)
	}
	if got := req.GetText(); got != "" {
		t.Fatalf("走 secret_ref 分支时 Text 必须为空（明文不过传输边界），实际：%q", got)
	}

	t.Run("非机密文本走text分支", func(t *testing.T) {
		if err := synth.Perform(context.Background(), fc, target, Action{
			Type: skillpkg.NodeTypeText,
			Text: "无线耳机",
		}); err != nil {
			t.Fatalf("Perform 不应报错：%v", err)
		}
		req := fc.typeReqs[len(fc.typeReqs)-1]
		if req.GetText() != "无线耳机" || req.GetSecretRef() != "" {
			t.Fatalf("明文文本应走 text 分支，实际 text=%q secret_ref=%q", req.GetText(), req.GetSecretRef())
		}
	})
}

func TestSecretVaultResolveFailureLeaksNoPlaintext(t *testing.T) {
	okRef, missingRef := "%vault:ecom-x.login%", "%vault:ecom-x.totp%"
	e := &engine{
		// okRef 先成功解引用（明文已入内存），missingRef 随后失败——错误信息
		// 必须只见占位，不见任何已解引用的明文。
		ip:  NewInterpreter(NewPlaceholderSynthesizer(1), WithVaultResolver(fakeVault{okRef: testSecretPlain})),
		pkg: &skillpkg.SkillPackage{IO: skillpkg.IO{Secrets: []string{okRef, missingRef}}},
		rc:  newRunContext(nil),
	}
	err := e.derefSecrets(context.Background())
	if err == nil {
		t.Fatalf("缺失机密应中止回放")
	}
	msg := err.Error()
	if !strings.Contains(msg, missingRef) {
		t.Fatalf("错误信息应指明失败的占位引用 %q，实际：%q", missingRef, msg)
	}
	if strings.Contains(msg, testSecretPlain) {
		t.Fatalf("错误信息泄漏明文：%q", msg)
	}
}

func TestSecretPassthroughWhenNoVaultResolver(t *testing.T) {
	// 未注入 VaultResolver 时不解引用：占位以 secret_ref 形态穿透到传输层
	// 由驱动侧解引用（secrets.go 文档语义），不报错也不入内存。
	e := &engine{
		ip:  NewInterpreter(NewPlaceholderSynthesizer(1)),
		pkg: &skillpkg.SkillPackage{IO: skillpkg.IO{Secrets: []string{testSecretRef}}},
		rc:  newRunContext(nil),
	}
	if err := e.derefSecrets(context.Background()); err != nil {
		t.Fatalf("未注入 VaultResolver 时不应报错：%v", err)
	}
	if _, ok := e.rc.SecretByRef(testSecretRef); ok {
		t.Fatalf("未注入 VaultResolver 时机密不应入内存")
	}
}
