// rest.go 实现本地 REST 程序化调用面（mcp-agent-interface 任务 2.3，spec
// 「本地程序化调用面（I-6）」）：与 MCP 面同一注册表与 dispatch 管道
// （HTTP + JSON），无任何 Agent/MCP 会话在场时程序化调用全部工具；
// 工具清单与服务器状态查询（脱敏）。gRPC 承载留 M6，语义单源不变。
package mcpserver

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/agenttools"
)

// restToolEntry 是工具清单条目的线格式（与 MCP tools/list 同一注册表产物）。
type restToolEntry struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"input_schema"`
}

// mountREST 把 REST 端点挂载到组件监听 mux：
//
//	GET  /api/tools        工具清单（与 MCP tools/list 同源）
//	POST /api/tools/{name} 调用工具（body 为入参 JSON 对象，空 body 视为 {}）
//	GET  /api/status       服务器状态（监听端点/在场会话数/工具数/Run 数）
func (c *Component) mountREST(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/tools", c.handleListTools)
	mux.HandleFunc("POST /api/tools/{name}", c.handleCallTool)
	mux.HandleFunc("GET /api/status", c.handleStatus)
}

func (c *Component) handleListTools(w http.ResponseWriter, r *http.Request) {
	tools := c.tools.Tools()
	entries := make([]restToolEntry, 0, len(tools))
	for _, t := range tools {
		entries = append(entries, restToolEntry{
			Name:        t.Name,
			Description: t.Description,
			InputSchema: t.InputSchema,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"tools": entries})
}

func (c *Component) handleCallTool(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	args, err := decodeArgs(r.Body)
	if err != nil {
		writeError(w, http.StatusBadRequest, "请求 body 必须是 JSON 对象: "+err.Error())
		return
	}

	start := time.Now()
	// sessionID 恒空串：程序化调用不登记 Run 归属，其认知需求按 detached
	// 处理（spec「程序化调用不登记归属」）。
	resp, err := c.callTool(r.Context(), name, args, "")
	if err != nil {
		var unknown *agenttools.ErrUnknownTool
		var badArg *agenttools.ErrBadArg
		switch {
		case errors.As(err, &unknown):
			writeError(w, http.StatusNotFound, err.Error())
		case errors.As(err, &badArg):
			writeError(w, http.StatusBadRequest, err.Error())
		default:
			writeError(w, http.StatusInternalServerError, err.Error())
		}
		return
	}

	// 结构化调用日志：工具名/耗时/语义码，不含任何入参（I-5 脱敏）。
	code := ""
	if resp.Error != nil {
		code = resp.Error.Code
	}
	c.logger.Info("rest tool call",
		"tool", name, "ok", resp.OK, "code", code,
		"elapsed_ms", time.Since(start).Milliseconds())

	// ok=false 的语义信封也是 200：业务状态而非协议错误（design D8）。
	writeJSON(w, http.StatusOK, resp)
}

func (c *Component) handleStatus(w http.ResponseWriter, r *http.Request) {
	sessions, runs := c.sessions.Counts()
	writeJSON(w, http.StatusOK, map[string]any{
		"endpoint": c.Endpoint(),
		"sessions": sessions,
		"tools":    len(c.tools.Tools()),
		"runs":     runs,
	})
}

// decodeArgs 解析入参 body：空 body 视为 {}；非对象 JSON 报错。
func decodeArgs(body io.Reader) (map[string]any, error) {
	raw, err := io.ReadAll(body)
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 {
		return map[string]any{}, nil
	}
	var args map[string]any
	if err := json.Unmarshal(raw, &args); err != nil {
		return nil, err
	}
	if args == nil {
		args = map[string]any{}
	}
	return args, nil
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{"error": msg})
}
