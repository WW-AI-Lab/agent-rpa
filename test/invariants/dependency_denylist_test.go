package invariants

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// allowedRequires 是 go.mod 第三方依赖白名单——每个条目都须有对应 change 的
// design.md 论证。白名单是最强断言：任何未论证的新增依赖都会让本测试失败。
var allowedRequires = map[string]bool{
	"gopkg.in/yaml.v3": true,
	// gRPC/protobuf 运行时：browsernode-contract 的 BrowserNode gRPC 契约与生成
	// stub 依赖之，是 M0 各契约 change 共享的基础设施（见该 change design.md
	// 「Complexity and Exceptions」）。仅用于契约 stub，不引入 LLM/浏览器驱动依赖。
	"google.golang.org/grpc":     true,
	"google.golang.org/protobuf": true,
	// 技能包契约（skill-package-schema design.md「Complexity and Exceptions」）：
	// JSON Schema 校验库（draft 2020-12）与纯 Go SQLite 驱动（无 CGO，守单二进制形态）。
	// x/text 是 jsonschema v6 错误文案 API 的必需入参，本就在其传递闭包内。
	"github.com/santhosh-tekuri/jsonschema/v6": true,
	"modernc.org/sqlite":                       true,
	"golang.org/x/text":                        true,
	// TOTP 生成（orchestration-governance design.md「Complexity and Exceptions」
	// 与 Open Questions 选型）：vault 的 OTP/2FA 托管用成熟 RFC 6238 实现
	// （MIT 许可），不含任何 LLM/驱动依赖。
	"github.com/pquerna/otp": true,
	// XLSX 读写（batch-parameter-template design.md D10）：参数模板的数据
	// 校验（枚举下拉/数值范围）、隐藏 _schema sheet、列注释需要 OOXML 能力，
	// Go 标准库不具备。BSD-3-Clause、活跃维护；依赖隔离在 internal/batch
	// 的模板编解码文件内，语义层零依赖，不含任何 LLM/驱动依赖。
	"github.com/xuri/excelize/v2": true,
	// Gin（web-management-api design D1/D10）：仅作为 daemon 同 listener
	// 下 /api/v1 的 router/middleware，MIT 许可；静态守护限制 import 只能
	// 出现在 internal/webapi，禁止 Engine.Run/第二 listener。
	"github.com/gin-gonic/gin": true,
	// MCP 协议 SDK（agent-driver-adapters design.md D2）：协议实现而非厂商
	// LLM SDK——MCP client 适配器（Codex stdio 形态）与 M5 inbound MCP server
	// 一次引入两处复用。类型封装在 internal/cognition/adapters 包内不出导出面
	// （8.6 静态校验守护）；MIT 许可、官方维护；回退路径为手写最小 stdio client。
	"github.com/modelcontextprotocol/go-sdk": true,
	// Postgres driver 与 S3 兼容 SDK（service-mode-multinode design.md
	// Open Questions 选型决议，D4/D5）：pgx（MIT，纯 Go）承载控制面存储的
	// Postgres 后端、minio-go（Apache-2.0，S3 兼容不锁厂商）承载 artifacts
	// 对象存储后端。二者只在服务化装配路径使用（internal/registry/pg.go、
	// internal/locator/pg.go、internal/sensing/artifact_object.go），本地
	// 默认路径（UDS/SQLite/本地文件）零消费，不含任何 LLM/驱动依赖。
	"github.com/jackc/pgx/v5":      true,
	"github.com/minio/minio-go/v7": true,
}

// forbiddenPrefixes 是模块路径前缀黑名单，作为未来白名单放宽后的兜底：
// LLM/模型厂商 SDK 守 I-4/I-6（回放期零 LLM、底座不内置 Agent），
// 浏览器驱动库守 I-1（上层只依赖 BrowserNode 接口，驱动隔离在 drivers/ 子进程）。
var forbiddenPrefixes = []struct {
	prefix string
	reason string
}{
	// —— LLM / 模型厂商 SDK（I-4/I-6）——
	{"github.com/openai/", "OpenAI SDK"},
	{"github.com/sashabaranov/go-openai", "OpenAI 社区 SDK"},
	{"github.com/anthropics/", "Anthropic SDK"},
	{"github.com/liushuangls/go-anthropic", "Anthropic 社区 SDK"},
	{"github.com/google/generative-ai-go", "Gemini SDK"},
	{"cloud.google.com/go/vertexai", "Vertex AI SDK"},
	{"cloud.google.com/go/aiplatform", "Google AI Platform SDK"},
	{"github.com/aws/aws-sdk-go", "AWS SDK（含 Bedrock，前缀同时覆盖 v2）"},
	{"github.com/cohere-ai/", "Cohere SDK"},
	{"github.com/mistralai/", "Mistral SDK"},
	{"github.com/ollama/", "Ollama 客户端"},
	{"github.com/tmc/langchaingo", "LangChain Go"},
	// —— 浏览器驱动库（I-1）——
	{"github.com/playwright-community/", "Playwright Go 绑定"},
	{"github.com/go-rod/", "Rod CDP 驱动"},
	{"github.com/chromedp/", "chromedp CDP 驱动"},
	{"github.com/tebeka/selenium", "Selenium 绑定"},
	{"github.com/sclevine/agouti", "Agouti WebDriver 库"},
}

// goModRequire 是 go.mod 中一条 require 记录。区分 indirect：
// 白名单只约束直接依赖（间接依赖由传递闭包决定，无法逐条白名单化），
// 黑名单则对直接+间接全量扫描——LLM SDK 即便是传递引入也违反不变量。
type goModRequire struct {
	path     string
	indirect bool
}

// parseGoModRequires 用纯文本解析提取 go.mod 中全部 require 的模块路径。
// 刻意不引入 golang.org/x/mod：解析器自身不能违反白名单。
func parseGoModRequires(content string) []goModRequire {
	var requires []goModRequire
	inBlock := false
	for _, line := range strings.Split(content, "\n") {
		indirect := false
		// 去掉行内注释后再取字段；`// indirect` 标注单独记录。
		if idx := strings.Index(line, "//"); idx >= 0 {
			indirect = strings.Contains(line[idx:], "indirect")
			line = line[:idx]
		}
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		switch {
		case inBlock:
			if line == ")" {
				inBlock = false
				continue
			}
			if fields := strings.Fields(line); len(fields) >= 2 {
				requires = append(requires, goModRequire{path: fields[0], indirect: indirect})
			}
		case line == "require (":
			inBlock = true
		case strings.HasPrefix(line, "require "):
			if fields := strings.Fields(line); len(fields) >= 3 {
				requires = append(requires, goModRequire{path: fields[1], indirect: indirect})
			}
		}
	}
	return requires
}

func loadGoModRequires(t *testing.T) []goModRequire {
	t.Helper()
	path := filepath.Join(moduleRoot(t), "go.mod")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读取 %s 失败: %v", path, err)
	}
	return parseGoModRequires(string(data))
}

// TestGoModThirdPartyWhitelist 守护 I-4/I-6（任务 5.2，白名单侧）：
// go.mod 的直接 require 集合必须恰好等于允许清单（当前仅 gopkg.in/yaml.v3）。
func TestGoModThirdPartyWhitelist(t *testing.T) {
	requires := loadGoModRequires(t)
	if len(requires) == 0 {
		t.Fatal("go.mod 未解析出任何 require，解析逻辑或文件内容异常")
	}
	var direct []string
	for _, req := range requires {
		if !req.indirect {
			direct = append(direct, req.path)
		}
	}
	for _, mod := range direct {
		if !allowedRequires[mod] {
			t.Errorf("go.mod 出现白名单之外的直接依赖 %q；新增依赖须先在 change 的 design.md 论证", mod)
		}
	}
	if len(direct) != len(allowedRequires) {
		t.Errorf("go.mod 直接 require 数量 = %d, want %d（当前：%v）", len(direct), len(allowedRequires), direct)
	}
}

// TestGoModNoForbiddenDependencyPrefixes 守护 I-4/I-6 与 I-1（任务 5.2，黑名单侧）：
// 直接与间接依赖都不得命中 LLM SDK 或浏览器驱动库前缀。白名单放宽后本测试仍然兜底。
func TestGoModNoForbiddenDependencyPrefixes(t *testing.T) {
	requires := loadGoModRequires(t)
	for _, req := range requires {
		for _, f := range forbiddenPrefixes {
			if strings.HasPrefix(req.path, f.prefix) {
				t.Errorf("依赖 %q 命中禁止前缀 %q（%s），违反架构不变量", req.path, f.prefix, f.reason)
			}
		}
	}
}

// TestParseGoModRequires 覆盖解析器本身：单行与块状 require、行内注释、indirect。
// 解析器出 bug 会让上面两个守护测试静默失效，所以它自己也要有测试。
func TestParseGoModRequires(t *testing.T) {
	content := `module example

go 1.26.0

require gopkg.in/yaml.v3 v3.0.1

require (
	github.com/foo/bar v1.2.3
	github.com/baz/qux v0.1.0 // indirect
)
`
	got := parseGoModRequires(content)
	want := []goModRequire{
		{path: "gopkg.in/yaml.v3"},
		{path: "github.com/foo/bar"},
		{path: "github.com/baz/qux", indirect: true},
	}
	if len(got) != len(want) {
		t.Fatalf("requires = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("requires = %v, want %v", got, want)
		}
	}
}
