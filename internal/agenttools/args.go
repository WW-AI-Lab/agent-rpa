// args.go 提供 handler 侧的入参提取助手：工具入参是 JSON 解码后的
// map[string]any，取值错误一律以"指明参数路径的协议级错误"返回
// （design D8：参数错误不进语义信封）。
package agenttools

import (
	"encoding/json"
	"fmt"
)

// ErrBadArg 是参数错误：协议级呈现，Param 指明参数路径。
type ErrBadArg struct {
	Param   string
	Message string
}

func (e *ErrBadArg) Error() string {
	return fmt.Sprintf("agenttools: 参数 %s %s", e.Param, e.Message)
}

func badArg(param, format string, args ...any) *ErrBadArg {
	return &ErrBadArg{Param: param, Message: fmt.Sprintf(format, args...)}
}

// argString 取可选字符串参数；缺席返回空串。
func argString(args map[string]any, key string) (string, error) {
	v, ok := args[key]
	if !ok || v == nil {
		return "", nil
	}
	s, ok := v.(string)
	if !ok {
		return "", badArg(key, "必须是字符串")
	}
	return s, nil
}

// requireString 取必填字符串参数。
func requireString(args map[string]any, key string) (string, error) {
	s, err := argString(args, key)
	if err != nil {
		return "", err
	}
	if s == "" {
		return "", badArg(key, "是必填参数")
	}
	return s, nil
}

// argInt64 取可选整数参数（JSON 数字解码为 float64，双形态兼容）。
func argInt64(args map[string]any, key string) (int64, error) {
	v, ok := args[key]
	if !ok || v == nil {
		return 0, nil
	}
	switch n := v.(type) {
	case float64:
		return int64(n), nil
	case int64:
		return n, nil
	case int:
		return int64(n), nil
	case json.Number:
		i, err := n.Int64()
		if err != nil {
			return 0, badArg(key, "必须是整数")
		}
		return i, nil
	default:
		return 0, badArg(key, "必须是整数")
	}
}

// argMap 取可选对象参数。
func argMap(args map[string]any, key string) (map[string]any, error) {
	v, ok := args[key]
	if !ok || v == nil {
		return nil, nil
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, badArg(key, "必须是对象")
	}
	return m, nil
}

// argStringMap 取可选的字符串值对象参数（如 intent_params）。
func argStringMap(args map[string]any, key string) (map[string]string, error) {
	m, err := argMap(args, key)
	if err != nil || len(m) == 0 {
		return nil, err
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		s, ok := v.(string)
		if !ok {
			return nil, badArg(key+"."+k, "必须是字符串")
		}
		out[k] = s
	}
	return out, nil
}

// objectSchema 构造工具入参 JSON schema 的公共形状。
func objectSchema(props map[string]any, required ...string) map[string]any {
	s := map[string]any{
		"type":       "object",
		"properties": props,
	}
	if len(required) > 0 {
		req := make([]any, len(required))
		for i, r := range required {
			req[i] = r
		}
		s["required"] = req
	}
	return s
}
