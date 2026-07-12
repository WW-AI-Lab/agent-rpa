// boundary_test.go 覆盖 spec「OTP/2FA 托管与人工回填审批点」的硬挑战
// scenario（tasks 4.3）与本切片的 import 边界守护：vault 对硬挑战只有
// "升级人工"这一条语义路径（ErrHardChallenge 哨兵），源码层面不存在也不得
// 引入任何自动对抗依赖（蓝图 00 §6/N3）。
package vault

import (
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"os"
	"strings"
	"testing"
)

// Scenario《硬挑战升级人工而非自动对抗》的类型面：哨兵错误存在、可经
// errors.Is 穿透包装判定——orchestrator 据此把 Run 导向审批点（NeedsHuman）。
// vault 不提供任何"尝试自动通过硬挑战"的 API，这一点由下方 import 守护
// 与 API 面共同锁定。
func TestHardChallengeSentinelEscalatesToHuman(t *testing.T) {
	wrapped := fmt.Errorf("回放步骤 step7 命中图形验证码: %w", ErrHardChallenge)
	if !errors.Is(wrapped, ErrHardChallenge) {
		t.Fatal("ErrHardChallenge 无法经 errors.Is 判定")
	}
	if !strings.Contains(ErrHardChallenge.Error(), "人工") {
		t.Errorf("哨兵语义未表达升级人工: %v", ErrHardChallenge)
	}
	if !strings.Contains(ErrHardChallenge.Error(), "禁止自动对抗") {
		t.Errorf("哨兵语义未表达禁止对抗: %v", ErrHardChallenge)
	}
}

// import 边界守护（与 orchestrator/boundary_test.go 同款手法）：vault 非测试
// 源文件不得 import 治理边界外的组件（cognition/orchestrator/policy/
// observability/transport）、LLM SDK 与任何验证码对抗/打码服务包。
func TestVaultImportBoundary(t *testing.T) {
	forbiddenInternal := []string{
		"github.com/WW-AI-Lab/Agent-RPA/internal/cognition",
		"github.com/WW-AI-Lab/Agent-RPA/internal/orchestrator",
		"github.com/WW-AI-Lab/Agent-RPA/internal/policy",
		"github.com/WW-AI-Lab/Agent-RPA/internal/observability",
		"github.com/WW-AI-Lab/Agent-RPA/internal/transport",
	}
	// LLM 与验证码对抗包名特征：命中即视为越界（大小写不敏感）。
	markers := []string{
		"openai", "anthropic", "langchain", "genai", "llm", "bedrock", "vertexai",
		"captcha", "capsolver", "capmonster", "tesseract", "antibot",
	}

	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	checked := 0
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		checked++
		f, err := parser.ParseFile(fset, name, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("解析 %s: %v", name, err)
		}
		for _, imp := range f.Imports {
			path := strings.Trim(imp.Path.Value, `"`)
			for _, bad := range forbiddenInternal {
				if path == bad || strings.HasPrefix(path, bad+"/") {
					t.Errorf("%s import 了 %s：vault 切片禁止此依赖边", name, path)
				}
			}
			lower := strings.ToLower(path)
			for _, marker := range markers {
				if strings.Contains(lower, marker) {
					t.Errorf("%s import 了疑似 LLM/验证码对抗包 %s（N3：硬挑战禁止自动绕过）", name, path)
				}
			}
		}
	}
	if checked == 0 {
		t.Fatal("守护测试没扫到任何源文件，检查工作目录")
	}
}
