package mcpserver

// REST 程序化面单测（mcp-agent-interface 任务 2.3 完成标准：httptest 下
// 全部工具可调、双面工具集合一致、状态查询、信封与协议错误路径，spec
// 「本地程序化调用面（I-6）」「工具注册单一入口与可发现性」）。
// MCP 面的一致性由 server_test.go 的 13 工具用例与本用例经同一注册表
// 传递保证，此处只断言 REST 侧与注册表一致。

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/internal/agenttools"
)

// wantRESTToolNames 是蓝图 06 §2 的 13 工具清单（升序，与 Registry.Tools 一致）。
var wantRESTToolNames = []string{
	"act", "approve", "close_session", "diff_skill", "explore_task",
	"extract", "generate_template", "get_skill", "observe",
	"open_session", "run_batch", "run_skill", "search_skills",
}

// newRESTServer 以给定注册表构造未 Start 的组件并挂载 REST 面。
func newRESTServer(t *testing.T, reg *agenttools.Registry) (*Component, *httptest.Server) {
	t.Helper()
	cfg := Config{Enabled: true, Listen: "127.0.0.1:0",
		MaxSessions: 4, MaxRuns: 8, AdapterName: DefaultAdapterName}
	c := New(cfg, reg)
	mux := http.NewServeMux()
	c.mountREST(mux)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return c, srv
}

func newFullToolsetServer(t *testing.T) (*Component, *httptest.Server) {
	t.Helper()
	reg, err := agenttools.NewToolset(agenttools.Deps{})
	if err != nil {
		t.Fatalf("NewToolset: %v", err)
	}
	return newRESTServer(t, reg)
}

// getToolList 请求 GET /api/tools 并解回清单。
func getToolList(t *testing.T, srv *httptest.Server) []restToolEntry {
	t.Helper()
	resp, err := http.Get(srv.URL + "/api/tools")
	if err != nil {
		t.Fatalf("GET /api/tools: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/tools status = %d, want 200", resp.StatusCode)
	}
	var body struct {
		Tools []restToolEntry `json:"tools"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatalf("decode /api/tools: %v", err)
	}
	return body.Tools
}

// Scenario: 13 工具经 GET /api/tools 枚举齐全，逐个 POST（空对象 body）——
// deps 全空时业务 handler 返回 UNAVAILABLE 信封（200）或参数协议错误（400），
// 两类都合法，关键是不 panic、不 5xx（I-6：清单形状稳定、失败诚实）。
func TestRESTAllToolsCallable(t *testing.T) {
	_, srv := newFullToolsetServer(t)

	tools := getToolList(t, srv)
	if len(tools) != len(wantRESTToolNames) {
		t.Fatalf("工具清单数 = %d, want %d", len(tools), len(wantRESTToolNames))
	}
	for i, want := range wantRESTToolNames {
		if tools[i].Name != want {
			t.Errorf("tools[%d] = %q, want %q", i, tools[i].Name, want)
		}
	}

	for _, tool := range tools {
		t.Run(tool.Name, func(t *testing.T) {
			resp, err := http.Post(srv.URL+"/api/tools/"+tool.Name,
				"application/json", bytes.NewReader([]byte(`{}`)))
			if err != nil {
				t.Fatalf("POST: %v", err)
			}
			defer resp.Body.Close()
			raw, _ := io.ReadAll(resp.Body)
			switch resp.StatusCode {
			case http.StatusOK:
				var envelope Response
				if err := json.Unmarshal(raw, &envelope); err != nil {
					t.Fatalf("200 body 不是 Response 信封: %v (%s)", err, raw)
				}
				if !envelope.OK && envelope.Error == nil {
					t.Errorf("ok=false 时必须携带 error 信封: %s", raw)
				}
			case http.StatusBadRequest:
				// 参数协议错误：合法路径。
			default:
				t.Errorf("status = %d, want 200 或 400: %s", resp.StatusCode, raw)
			}
		})
	}
}

// Scenario: 双面工具集合一致——REST 清单与注册表元数据逐一相等
// （name/description/schema；MCP 面经同一注册表传递保证一致）。
func TestRESTToolListMatchesRegistry(t *testing.T) {
	c, srv := newFullToolsetServer(t)

	fromREST := getToolList(t, srv)
	fromRegistry := c.tools.Tools()
	if len(fromREST) != len(fromRegistry) {
		t.Fatalf("REST 清单数 = %d, 注册表 = %d", len(fromREST), len(fromRegistry))
	}
	for i, reg := range fromRegistry {
		rest := fromREST[i]
		if rest.Name != reg.Name {
			t.Errorf("[%d] name = %q, want %q", i, rest.Name, reg.Name)
		}
		if rest.Description != reg.Description {
			t.Errorf("[%d] description 不一致: %q vs %q", i, rest.Description, reg.Description)
		}
		// schema 经 JSON 规范化比较（encoding/json 对 map key 排序，
		// 序列化即规范形）：REST 线格式与注册表产物必须逐字节一致。
		wantSchema, err := json.Marshal(reg.InputSchema)
		if err != nil {
			t.Fatalf("marshal registry schema: %v", err)
		}
		gotSchema, err := json.Marshal(rest.InputSchema)
		if err != nil {
			t.Fatalf("marshal rest schema: %v", err)
		}
		if !bytes.Equal(gotSchema, wantSchema) {
			t.Errorf("[%d] %s schema 不一致:\n got %s\nwant %s",
				i, reg.Name, gotSchema, wantSchema)
		}
	}
}

// Scenario: 服务器状态可查询——endpoint/sessions/tools/runs 字段齐备，
// 不含任何机密（未 Start 时 endpoint 为空串）。
func TestRESTStatus(t *testing.T) {
	c, srv := newFullToolsetServer(t)

	resp, err := http.Get(srv.URL + "/api/status")
	if err != nil {
		t.Fatalf("GET /api/status: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	var status map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&status); err != nil {
		t.Fatalf("decode: %v", err)
	}
	for _, key := range []string{"endpoint", "sessions", "tools", "runs"} {
		if _, ok := status[key]; !ok {
			t.Errorf("状态缺少字段 %q: %v", key, status)
		}
	}
	if status["endpoint"] != c.Endpoint() {
		t.Errorf("endpoint = %v, want %q", status["endpoint"], c.Endpoint())
	}
	if status["sessions"] != float64(0) {
		t.Errorf("sessions = %v, want 0", status["sessions"])
	}
	if status["tools"] != float64(len(c.tools.Tools())) {
		t.Errorf("tools = %v, want %d", status["tools"], len(c.tools.Tools()))
	}
}

// Scenario: 信封与协议错误路径——语义信封（NEEDS_HUMAN）是 200 业务状态；
// 未知工具 404；ErrBadArg 400（design D8：协议级 error 只留协议/参数错误）。
func TestRESTErrorPaths(t *testing.T) {
	reg := agenttools.NewRegistry()
	mustRegister := func(tool agenttools.Tool) {
		if err := reg.Register(tool); err != nil {
			t.Fatalf("Register(%s): %v", tool.Name, err)
		}
	}
	mustRegister(agenttools.Tool{
		Name:        "fake_needs_human",
		Description: "test",
		InputSchema: map[string]any{"type": "object"},
		Handler: func(ctx context.Context, call *agenttools.Call) (any, error) {
			return nil, &agenttools.ToolError{
				Code: agenttools.CodeNeedsHuman, RunID: "run-7", SessionID: "session-7",
				SnapshotID: "snapshot-7", Epoch: 7, Reason: "captcha",
			}
		},
	})
	mustRegister(agenttools.Tool{
		Name:        "fake_bad_arg",
		Description: "test",
		InputSchema: map[string]any{"type": "object"},
		Handler: func(ctx context.Context, call *agenttools.Call) (any, error) {
			return nil, &agenttools.ErrBadArg{Param: "skill_ref", Message: "是必填参数"}
		},
	})
	_, srv := newRESTServer(t, reg)

	t.Run("语义信封是 200 业务状态", func(t *testing.T) {
		// 空 body（非空对象）：视为 {}。
		resp, err := http.Post(srv.URL+"/api/tools/fake_needs_human", "application/json", nil)
		if err != nil {
			t.Fatalf("POST: %v", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200（信封承载业务状态）", resp.StatusCode)
		}
		var envelope Response
		if err := json.NewDecoder(resp.Body).Decode(&envelope); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if envelope.OK {
			t.Error("ok = true, want false")
		}
		if envelope.Error == nil || envelope.Error.Code != "NEEDS_HUMAN" {
			t.Fatalf("error = %+v, want code NEEDS_HUMAN", envelope.Error)
		}
		if envelope.Error.RunID != "run-7" || envelope.Error.SessionID != "session-7" ||
			envelope.Error.SnapshotID != "snapshot-7" || envelope.Error.Epoch != 7 || envelope.Error.Reason != "captcha" {
			t.Errorf("信封结构化字段不齐: %+v", envelope.Error)
		}
	})

	t.Run("未知工具 404", func(t *testing.T) {
		resp, err := http.Post(srv.URL+"/api/tools/no_such_tool", "application/json",
			bytes.NewReader([]byte(`{}`)))
		if err != nil {
			t.Fatalf("POST: %v", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("status = %d, want 404", resp.StatusCode)
		}
		assertErrorBody(t, resp.Body)
	})

	t.Run("参数错误 400", func(t *testing.T) {
		resp, err := http.Post(srv.URL+"/api/tools/fake_bad_arg", "application/json",
			bytes.NewReader([]byte(`{}`)))
		if err != nil {
			t.Fatalf("POST: %v", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("status = %d, want 400", resp.StatusCode)
		}
		assertErrorBody(t, resp.Body)
	})

	t.Run("非法 JSON body 400", func(t *testing.T) {
		resp, err := http.Post(srv.URL+"/api/tools/fake_needs_human", "application/json",
			bytes.NewReader([]byte(`[1,2]`)))
		if err != nil {
			t.Fatalf("POST: %v", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("status = %d, want 400", resp.StatusCode)
		}
	})
}

// assertErrorBody 断言协议错误响应携带 {"error": "..."} 形状。
func assertErrorBody(t *testing.T, body io.Reader) {
	t.Helper()
	var e struct {
		Error string `json:"error"`
	}
	if err := json.NewDecoder(body).Decode(&e); err != nil {
		t.Fatalf("协议错误 body 解码失败: %v", err)
	}
	if e.Error == "" {
		t.Error(`协议错误响应缺少 "error" 字段`)
	}
}
