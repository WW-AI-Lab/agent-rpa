// mcpclient_fake_test.go 提供进程内 fake codex MCP server（tasks 2 测试要求）：
// 用官方 SDK 的 mcp.NewServer + InMemoryTransport 模拟 codex/codex-reply 两工具
// 的 threadId 分配/续写/失效，供适配器测试零子进程闭环。fake 只记录与响应，
// 断言留在测试体内。
package adapters

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition"
)

// fakeCall 是 fake server 收到的一次工具调用记录。
type fakeCall struct {
	Tool string
	Args map[string]any
}

type fakeCodexServer struct {
	server     *mcp.Server
	createTool string
	replyTool  string
	threadKey  string
	promptKey  string

	mu             sync.Mutex
	threadSeq      int
	liveThreads    map[string]bool
	calls          []fakeCall
	dialCount      int
	serverSessions []*mcp.ServerSession

	model            string
	usageIn          int64
	usageOut         int64
	omitUsage        bool
	usageInMeta      bool
	blockUntilCancel bool
}

// newFakeCodexServer 以缺省工具名/参数名（codex / codex-reply / threadId /
// prompt）构建 fake server。
func newFakeCodexServer(t *testing.T) *fakeCodexServer {
	return newFakeCodexServerWithNames(t, defaultToolCreate, defaultToolReply,
		defaultThreadParam, defaultPromptParam)
}

func newFakeCodexServerWithNames(t *testing.T, createTool, replyTool, threadKey, promptKey string) *fakeCodexServer {
	t.Helper()
	s := &fakeCodexServer{
		createTool:  createTool,
		replyTool:   replyTool,
		threadKey:   threadKey,
		promptKey:   promptKey,
		liveThreads: map[string]bool{},
		model:       "codex-fake-model",
		usageIn:     120,
		usageOut:    45,
	}
	s.server = mcp.NewServer(&mcp.Implementation{Name: "fake-codex", Version: "0.0.1"}, nil)
	anyObject := map[string]any{"type": "object"}
	s.server.AddTool(&mcp.Tool{Name: createTool, InputSchema: anyObject}, s.handleCreate)
	s.server.AddTool(&mcp.Tool{Name: replyTool, InputSchema: anyObject}, s.handleReply)
	t.Cleanup(s.close)
	return s
}

// dial 建立一条到 fake server 的进程内 MCP 连接（含真实 initialize 握手），
// 形状与适配器的 dialer 注入点吻合。server 侧用 Background：连接生命周期
// 归 Close 管理，不绑定单次拨号 ctx（与生产 CommandTransport 语义一致）。
func (s *fakeCodexServer) dial(ctx context.Context) (*mcp.ClientSession, error) {
	st, ct := mcp.NewInMemoryTransports()
	ss, err := s.server.Connect(context.Background(), st, nil)
	if err != nil {
		return nil, err
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "praxis-test", Version: "0.0.1"}, nil)
	cs, err := client.Connect(ctx, ct, nil)
	if err != nil {
		_ = ss.Close()
		return nil, err
	}
	s.mu.Lock()
	s.dialCount++
	s.serverSessions = append(s.serverSessions, ss)
	s.mu.Unlock()
	return cs, nil
}

func (s *fakeCodexServer) close() {
	s.mu.Lock()
	sessions := s.serverSessions
	s.serverSessions = nil
	s.mu.Unlock()
	for _, ss := range sessions {
		_ = ss.Close()
	}
}

func (s *fakeCodexServer) handleCreate(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args := decodeFakeArgs(req.Params.Arguments)
	s.mu.Lock()
	s.calls = append(s.calls, fakeCall{Tool: s.createTool, Args: args})
	s.threadSeq++
	threadID := fmt.Sprintf("thread-%d", s.threadSeq)
	s.liveThreads[threadID] = true
	block := s.blockUntilCancel
	s.mu.Unlock()
	if block {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	prompt, _ := args[s.promptKey].(string)
	return s.respond(threadID, prompt), nil
}

func (s *fakeCodexServer) handleReply(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args := decodeFakeArgs(req.Params.Arguments)
	threadID, _ := args[s.threadKey].(string)
	s.mu.Lock()
	s.calls = append(s.calls, fakeCall{Tool: s.replyTool, Args: args})
	live := s.liveThreads[threadID]
	s.mu.Unlock()
	if !live {
		return &mcp.CallToolResult{
			IsError: true,
			Content: []mcp.Content{&mcp.TextContent{Text: fmt.Sprintf("thread not found: %s", threadID)}},
		}, nil
	}
	prompt, _ := args[s.promptKey].(string)
	return s.respond(threadID, prompt), nil
}

// schemaFromPrompt 从共享 codec 渲染的提问中提取 return_schema 名：
// fake 据此返回该 schema 的合法 JSON，模拟"按约回答"的 Agent。
var schemaFromPrompt = regexp.MustCompile(`## Return schema: ([A-Za-z]+)`)

func (s *fakeCodexServer) respond(threadID, prompt string) *mcp.CallToolResult {
	m := schemaFromPrompt.FindStringSubmatch(prompt)
	if m == nil {
		return &mcp.CallToolResult{
			IsError: true,
			Content: []mcp.Content{&mcp.TextContent{Text: "prompt missing return schema declaration"}},
		}
	}
	raw, ok := validRawFor[cognition.ReturnSchema(m[1])]
	if !ok {
		return &mcp.CallToolResult{
			IsError: true,
			Content: []mcp.Content{&mcp.TextContent{Text: "unknown return schema " + m[1]}},
		}
	}

	s.mu.Lock()
	meta := map[string]any{s.threadKey: threadID, "model": s.model}
	if !s.omitUsage {
		meta["usage"] = map[string]any{"input_tokens": s.usageIn, "output_tokens": s.usageOut}
	}
	inMeta := s.usageInMeta
	s.mu.Unlock()

	res := &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: raw}}}
	if inMeta {
		res.Meta = mcp.Meta(meta)
	} else {
		res.StructuredContent = meta
	}
	return res
}

// invalidateAllThreads 模拟 codex 侧会话丢失（进程重启/过期）：既有 threadId
// 全部失效，续写将报 thread not found。
func (s *fakeCodexServer) invalidateAllThreads() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.liveThreads = map[string]bool{}
}

func (s *fakeCodexServer) recordedCalls() []fakeCall {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]fakeCall, len(s.calls))
	copy(out, s.calls)
	return out
}

func (s *fakeCodexServer) dials() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.dialCount
}

func decodeFakeArgs(raw json.RawMessage) map[string]any {
	args := map[string]any{}
	_ = json.Unmarshal(raw, &args)
	return args
}
