package invariants

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/internal/config"
)

// llmEnvKeys 是常见 LLM 厂商密钥环境变量。测试内清空它们，
// 证明 daemon 启动路径不依赖任何一个（I-6：无 Agent 仍可启动）。
var llmEnvKeys = []string{
	"OPENAI_API_KEY",
	"ANTHROPIC_API_KEY",
	"GEMINI_API_KEY",
	"GOOGLE_API_KEY",
	"AZURE_OPENAI_API_KEY",
	"XAI_API_KEY",
	"DEEPSEEK_API_KEY",
	"MISTRAL_API_KEY",
	"COHERE_API_KEY",
	"GROQ_API_KEY",
	"OPENROUTER_API_KEY",
}

// TestDaemonStartsWithoutCognition 守护 I-6（任务 5.1）：
// cognition 段缺失 + 无任何 LLM 环境变量时，完整装配的 daemon 正常启动、
// healthz 200、statusz 汇报 cognition.configured=false 且不视为错误，最后干净退出。
func TestDaemonStartsWithoutCognition(t *testing.T) {
	for _, key := range llmEnvKeys {
		t.Setenv(key, "")
	}

	// cognition 段整段缺失（比显式空段更严格地对应「默认空 = 未配置」）。
	path := writeTempConfig(t, `
daemon:
  listen: "127.0.0.1:0"
  log:
    format: json
    level: info
`)
	cfg, src, err := config.Load(path)
	if err != nil {
		t.Fatalf("config.Load = %v, want nil", err)
	}
	if src.IsDefault() {
		t.Fatal("应加载临时配置文件而非内置默认")
	}
	if cfg.CognitionConfigured() {
		t.Fatal("cognition 段缺失时 CognitionConfigured() 应为 false")
	}

	d, srv := assembleDaemon(t, cfg, discardLogger())
	sigs, errCh := startDaemon(t, d, srv)

	code, _ := httpGetBody(t, "http://"+srv.Addr()+"/healthz")
	if code != http.StatusOK {
		t.Errorf("healthz = %d, want 200", code)
	}

	code, body := httpGetBody(t, "http://"+srv.Addr()+"/statusz")
	if code != http.StatusOK {
		t.Fatalf("statusz = %d, want 200", code)
	}
	var status struct {
		Cognition *struct {
			Configured bool `json:"configured"`
		} `json:"cognition"`
	}
	if err := json.Unmarshal([]byte(body), &status); err != nil {
		t.Fatalf("statusz body 不是合法 JSON: %v\n%s", err, body)
	}
	if status.Cognition == nil {
		t.Fatalf("statusz 缺少 cognition 字段: %s", body)
	}
	if status.Cognition.Configured {
		t.Errorf("cognition.configured = true, want false")
	}

	stopDaemon(t, sigs, errCh)
}
