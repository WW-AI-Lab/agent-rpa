package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// writeFile 在 dir 下写入配置文件并返回其路径。
func writeFile(t *testing.T, dir, name, content string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// isolate 把 cwd 与 HOME 都指向无配置文件的临时目录，并清空 PRAXIS_CONFIG，
// 保证定位逻辑不受开发机真实环境影响。返回 (cwd, home)。
func isolate(t *testing.T) (string, string) {
	t.Helper()
	cwd := t.TempDir()
	home := t.TempDir()
	t.Chdir(cwd)
	t.Setenv("HOME", home)
	t.Setenv(EnvConfigPath, "")
	return cwd, home
}

func TestLocatePriority(t *testing.T) {
	// 四级候选各自用不同端口标记，断言加载了正确的一份。
	tests := []struct {
		name       string
		explicit   bool
		env        bool
		cwd        bool
		home       bool
		wantOrigin Origin
		wantListen string
	}{
		{"显式路径优先于其余全部", true, true, true, true, OriginFlag, "127.0.0.1:7001"},
		{"环境变量优先于 cwd 与 home", false, true, true, true, OriginEnv, "127.0.0.1:7002"},
		{"cwd 优先于 home", false, false, true, true, OriginCWD, "127.0.0.1:7003"},
		{"仅 home 存在", false, false, false, true, OriginHome, "127.0.0.1:7004"},
		{"全部缺失回退默认", false, false, false, false, OriginDefault, DefaultListen},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cwd, home := isolate(t)
			other := t.TempDir()

			explicitPath := ""
			if tt.explicit {
				explicitPath = writeFile(t, other, "a.yaml", "daemon: {listen: \"127.0.0.1:7001\"}\n")
			}
			if tt.env {
				envPath := writeFile(t, other, "env.yaml", "daemon: {listen: \"127.0.0.1:7002\"}\n")
				t.Setenv(EnvConfigPath, envPath)
			}
			if tt.cwd {
				writeFile(t, cwd, FileName, "daemon: {listen: \"127.0.0.1:7003\"}\n")
			}
			if tt.home {
				writeFile(t, filepath.Join(home, ".praxis"), FileName, "daemon: {listen: \"127.0.0.1:7004\"}\n")
			}

			cfg, src, err := Load(explicitPath)
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if src.Origin != tt.wantOrigin {
				t.Errorf("Origin = %q, want %q", src.Origin, tt.wantOrigin)
			}
			if cfg.Daemon.Listen != tt.wantListen {
				t.Errorf("listen = %q, want %q", cfg.Daemon.Listen, tt.wantListen)
			}
		})
	}
}

func TestExplicitPathMissingIsError(t *testing.T) {
	// 显式路径表达了用户明确意图，缺失不得静默降级到其他候选。
	isolate(t)
	missing := filepath.Join(t.TempDir(), "nope.yaml")
	if _, _, err := Load(missing); err == nil {
		t.Fatal("期望显式路径缺失时报错，实际成功")
	}
	envMissing := filepath.Join(t.TempDir(), "nope-env.yaml")
	t.Setenv(EnvConfigPath, envMissing)
	if _, _, err := Load(""); err == nil {
		t.Fatal("期望 PRAXIS_CONFIG 路径缺失时报错，实际成功")
	}
}

func TestParseErrors(t *testing.T) {
	tests := []struct {
		name    string
		content string
	}{
		{"YAML 语法错误", "daemon: [unclosed\n"},
		{"未知顶层 key", "daemonn:\n  listen: \"127.0.0.1:7420\"\n"},
		{"类型不匹配", "daemon:\n  listen: [1, 2]\n"},
		{"非法时长格式", "daemon:\n  shutdown_timeout: banana\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			isolate(t)
			path := writeFile(t, t.TempDir(), "bad.yaml", tt.content)
			_, _, err := Load(path)
			if err == nil {
				t.Fatal("期望解析失败，实际成功")
			}
			if !strings.Contains(err.Error(), path) {
				t.Errorf("错误信息未包含文件路径 %s: %v", path, err)
			}
		})
	}
}

func TestEmptyFileYieldsDefaults(t *testing.T) {
	isolate(t)
	for name, content := range map[string]string{
		"零字节文件": "",
		"纯注释文件": "# 全部使用默认值\n",
	} {
		t.Run(name, func(t *testing.T) {
			path := writeFile(t, t.TempDir(), FileName, content)
			cfg, src, err := Load(path)
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if src.IsDefault() {
				t.Error("空文件存在时不应报告 default 来源")
			}
			assertDefaults(t, cfg)
		})
	}
}

func TestNoConfigFileFallsBackToDefaults(t *testing.T) {
	isolate(t)
	cfg, src, err := Load("")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !src.IsDefault() {
		t.Errorf("期望回退默认来源，实际 Origin = %q Path = %q", src.Origin, src.Path)
	}
	assertDefaults(t, cfg)
}

func assertDefaults(t *testing.T, cfg *Config) {
	t.Helper()
	if cfg.Daemon.Listen != DefaultListen {
		t.Errorf("listen = %q, want %q", cfg.Daemon.Listen, DefaultListen)
	}
	if cfg.Daemon.ShutdownTimeout.Duration() != 10*time.Second {
		t.Errorf("shutdown_timeout = %s, want 10s", cfg.Daemon.ShutdownTimeout.Duration())
	}
	if cfg.Daemon.Log.Format != "text" || cfg.Daemon.Log.Level != "info" {
		t.Errorf("log = %+v, want format=text level=info", cfg.Daemon.Log)
	}
	if cfg.Daemon.AllowRemote {
		t.Error("allow_remote 默认应为 false")
	}
	if cfg.CognitionConfigured() {
		t.Error("默认配置下 cognition 应为未配置状态（I-6）")
	}
	if len(cfg.Adapters) != 0 || len(cfg.Vault) != 0 {
		t.Error("默认配置下 adapters/vault 应为空占位")
	}
}

func TestValidationErrors(t *testing.T) {
	tests := []struct {
		name         string
		content      string
		wantContains []string
	}{
		{
			"非 loopback 且未 allow_remote 被拒",
			"daemon:\n  listen: \"0.0.0.0:7420\"\n",
			[]string{"daemon.listen", "loopback", "allow_remote"},
		},
		{
			"非法 log.level 列出合法取值",
			"daemon:\n  log: {level: verbose}\n",
			[]string{"daemon.log.level", "verbose", "debug|info|warn|error"},
		},
		{
			"非法 log.format 列出合法取值",
			"daemon:\n  log: {format: xml}\n",
			[]string{"daemon.log.format", "xml", "text|json"},
		},
		{
			"负 shutdown_timeout 被拒",
			"daemon:\n  shutdown_timeout: -5s\n",
			[]string{"daemon.shutdown_timeout", "正时长"},
		},
		{
			"零 shutdown_timeout 被拒",
			"daemon:\n  shutdown_timeout: 0s\n",
			[]string{"daemon.shutdown_timeout"},
		},
		{
			"非法 host:port 被拒",
			"daemon:\n  listen: \"not-an-address\"\n",
			[]string{"daemon.listen", "host:port"},
		},
		{
			"多项错误同时逐项列出",
			"daemon:\n  listen: \"0.0.0.0:7420\"\n  shutdown_timeout: -1s\n  log: {level: verbose, format: xml}\n",
			[]string{"daemon.listen", "daemon.shutdown_timeout", "daemon.log.level", "daemon.log.format"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			isolate(t)
			path := writeFile(t, t.TempDir(), FileName, tt.content)
			_, _, err := Load(path)
			if err == nil {
				t.Fatal("期望校验失败，实际成功")
			}
			for _, want := range tt.wantContains {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("错误信息缺少 %q:\n%v", want, err)
				}
			}
		})
	}
}

func TestLoopbackListenVariantsAccepted(t *testing.T) {
	for _, listen := range []string{"127.0.0.1:7420", "[::1]:7420", "localhost:7420"} {
		t.Run(listen, func(t *testing.T) {
			isolate(t)
			path := writeFile(t, t.TempDir(), FileName, "daemon:\n  listen: \""+listen+"\"\n")
			if _, _, err := Load(path); err != nil {
				t.Errorf("loopback 地址 %q 应通过校验: %v", listen, err)
			}
		})
	}
}

func TestAllowRemotePermitsNonLoopback(t *testing.T) {
	isolate(t)
	path := writeFile(t, t.TempDir(), FileName,
		"daemon:\n  listen: \"0.0.0.0:7420\"\n  allow_remote: true\n")
	cfg, _, err := Load(path)
	if err != nil {
		t.Fatalf("allow_remote: true 时非 loopback 应放行: %v", err)
	}
	if cfg.Daemon.Listen != "0.0.0.0:7420" {
		t.Errorf("listen = %q", cfg.Daemon.Listen)
	}
}

func TestPlaceholderSectionsPreserved(t *testing.T) {
	isolate(t)
	path := writeFile(t, t.TempDir(), FileName, `
cognition:
  driver: external-agent
  endpoint: "unix:///tmp/cog.sock"
adapters:
  mcp:
    enabled: true
vault:
  backend: file
`)
	cfg, _, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got := cfg.Cognition["driver"]; got != "external-agent" {
		t.Errorf("cognition.driver = %v", got)
	}
	if !cfg.CognitionConfigured() {
		t.Error("cognition 段非空时 CognitionConfigured 应为 true")
	}
	mcp, ok := cfg.Adapters["mcp"].(map[string]any)
	if !ok || mcp["enabled"] != true {
		t.Errorf("adapters.mcp 结构未保留: %#v", cfg.Adapters["mcp"])
	}
	if got := cfg.Vault["backend"]; got != "file" {
		t.Errorf("vault.backend = %v", got)
	}
}

func TestVaultPlaceholderPassthrough(t *testing.T) {
	// I-5 入口约束：占位符原样透传、解析阶段不解引用；
	// vault 段为空时含占位符的配置照常加载成功。
	isolate(t)
	path := writeFile(t, t.TempDir(), FileName, `
cognition:
  api_key: "%vault:ecom.login%"
`)
	cfg, _, err := Load(path)
	if err != nil {
		t.Fatalf("vault 段为空且含占位符时应加载成功: %v", err)
	}
	if got := cfg.Cognition["api_key"]; got != "%vault:ecom.login%" {
		t.Errorf("占位符未原样保留: %v", got)
	}
	if len(cfg.Vault) != 0 {
		t.Errorf("vault 段应保持空: %#v", cfg.Vault)
	}
}
