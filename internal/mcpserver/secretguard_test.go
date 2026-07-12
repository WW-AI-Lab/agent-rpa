package mcpserver

// 工具入参机密守卫单测（mcp-agent-interface 任务 2.5 完成标准：
// 占位受理/明文拒绝/日志无明文 三组，spec「工具入参机密守卫（I-5）」）。

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/internal/agenttools"
)

// Scenario: vault 占位入参被受理——凭据语义位置值整体为 %vault:...% 占位
// 时放行，引用经既有通道透传。
func TestGuardAcceptsVaultPlaceholders(t *testing.T) {
	cases := map[string]map[string]any{
		"secret_ref 占位": {
			"secret_ref": "%vault:ecom-x.login%",
		},
		"inputs 内凭据键值为占位": {
			"skill_ref": "checkout@ecom-x",
			"inputs": map[string]any{
				"password": "%vault:ecom-x.login%",
				"username": "alice",
			},
		},
		"凭据键值为空串（无机密可言）": {
			"token": "",
		},
		"普通业务参数": {
			"query": "查询 iPhone 15 的价格",
			"site":  "ecom-x",
			"count": float64(3),
		},
		"空入参":    {},
		"nil 入参": nil,
	}
	for name, args := range cases {
		t.Run(name, func(t *testing.T) {
			if verr := guardToolArgs("act", args); verr != nil {
				t.Errorf("guardToolArgs = %+v, want nil（受理）", verr)
			}
		})
	}
}

// Scenario: 疑似明文机密入参被拒绝——返回 SECRET_REJECTED、Param 指明参数
// 路径，且 Error() 串不含明文值本身（I-5：被拒明文不落错误串）。
func TestGuardRejectsPlaintextSecrets(t *testing.T) {
	cases := map[string]struct {
		args      map[string]any
		wantParam string
		plaintext string
	}{
		"凭据键携带明文口令": {
			args:      map[string]any{"password": "P@ssw0rd123"},
			wantParam: "/password",
			plaintext: "P@ssw0rd123",
		},
		"token 键携带 Bearer 串": {
			args:      map[string]any{"token": "Bearer abcdefghijklmnop1234"},
			wantParam: "/token",
			plaintext: "abcdefghijklmnop1234",
		},
		"嵌套对象内凭据键": {
			args: map[string]any{
				"inputs": map[string]any{"credential": "hunter2-plaintext"},
			},
			wantParam: "/inputs/credential",
			plaintext: "hunter2-plaintext",
		},
		"非凭据键但值命中 token 特征": {
			args:      map[string]any{"note": "Authorization: Bearer abcdefghijklmnop1234"},
			wantParam: "/note",
			plaintext: "abcdefghijklmnop1234",
		},
		"数组元素命中 token 特征": {
			args:      map[string]any{"values": []any{"ghp_abcdefghijklmnopqrst0123"}},
			wantParam: "/values/0",
			plaintext: "ghp_abcdefghijklmnopqrst0123",
		},
		"占位外拖带明文（Contains 判占位不够严的用例）": {
			args:      map[string]any{"password": "P@ss %vault:ecom-x.login%"},
			wantParam: "/password",
			plaintext: "P@ss",
		},
		"password=<明文> 内嵌于任意字符串值": {
			args:      map[string]any{"comment": "登录时 password=Sup3rS3cret! 即可"},
			wantParam: "/comment",
			plaintext: "Sup3rS3cret!",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			verr := guardToolArgs("act", tc.args)
			if verr == nil {
				t.Fatal("guardToolArgs = nil, want 拒绝")
			}
			if verr.Code != agenttools.CodeSecretRejected {
				t.Errorf("Code = %q, want %q", verr.Code, agenttools.CodeSecretRejected)
			}
			if verr.Param != tc.wantParam {
				t.Errorf("Param = %q, want %q", verr.Param, tc.wantParam)
			}
			if strings.Contains(verr.Error(), tc.plaintext) ||
				strings.Contains(verr.Message, tc.plaintext) {
				t.Errorf("错误串回显了被拒明文（I-5 违反）: %q", verr.Error())
			}
		})
	}
}

// Scenario: 明文被拒时不落任何日志/留痕——经 c.callTool 走完整管道，
// 断言 handler 不被调用、日志 buffer 与返回 Response 序列化后均无明文。
func TestGuardRejectionLeavesNoPlaintextTrace(t *testing.T) {
	const plaintext = "P@ssw0rd123"

	reg := agenttools.NewRegistry()
	handlerCalled := false
	if err := reg.Register(agenttools.Tool{
		Name:        "fake_tool",
		Description: "test",
		InputSchema: map[string]any{"type": "object"},
		Handler: func(ctx context.Context, call *agenttools.Call) (any, error) {
			handlerCalled = true
			return map[string]any{"ok": true}, nil
		},
	}); err != nil {
		t.Fatalf("Register: %v", err)
	}

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	cfg := Config{Enabled: true, Listen: "127.0.0.1:0",
		MaxSessions: 4, MaxRuns: 8, AdapterName: DefaultAdapterName}
	c := New(cfg, reg, WithLogger(logger))

	resp, err := c.callTool(context.Background(), "fake_tool",
		map[string]any{"password": plaintext}, "")
	if err != nil {
		t.Fatalf("callTool 协议级错误: %v", err)
	}
	if handlerCalled {
		t.Error("被拒调用不得到达 handler（守卫必须在 dispatch 前拦截）")
	}
	if resp.OK {
		t.Fatal("resp.OK = true, want false（SECRET_REJECTED 信封）")
	}
	if resp.Error == nil || resp.Error.Code != string(agenttools.CodeSecretRejected) {
		t.Fatalf("resp.Error = %+v, want code SECRET_REJECTED", resp.Error)
	}
	if resp.Error.Param != "/password" {
		t.Errorf("Param = %q, want /password", resp.Error.Param)
	}

	serialized, err := json.Marshal(resp)
	if err != nil {
		t.Fatalf("marshal resp: %v", err)
	}
	if strings.Contains(string(serialized), plaintext) {
		t.Errorf("Response 序列化后含被拒明文（I-5 违反）: %s", serialized)
	}
	if strings.Contains(logBuf.String(), plaintext) {
		t.Errorf("日志含被拒明文（I-5 违反）: %s", logBuf.String())
	}
}
