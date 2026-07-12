// errors.go 定义 adapters 包的结构化错误分类（tasks 1.1）。
// 约束（I-5）：任何错误信息不得包含已解析的凭据明文——凭据相关错误
// 只允许引用 %vault:...% 占位符名。
package adapters

import "errors"

var (
	// ErrSecretResolve：凭据占位解析失败（占位不存在 / resolver 不可用 /
	// 非法占位形态）。按该次 Invoke 的结构化失败返回，Router 降级人工。
	ErrSecretResolve = errors.New("adapters: secret placeholder resolution failed")

	// ErrBackendUnavailable：外部 Agent 后端不可达（子进程未起、连接拒绝、
	// 端点无响应等传输层失败）。
	ErrBackendUnavailable = errors.New("adapters: agent backend unavailable")

	// ErrDecode：Agent 输出未通过共享解码器的严格解码（非 JSON、未知形状、
	// 字段缺失）。不做启发式修补，一次失败即交 Router 降级（design D6）。
	ErrDecode = errors.New("adapters: agent output failed strict decoding")

	// ErrNoCallbackSession：信封的 run_id 无在场回调会话，或会话未声明
	// 反向认知请求能力（attached 专属适配器的降级触发条件）。
	ErrNoCallbackSession = errors.New("adapters: no attached callback session for run")

	// ErrNotConfigured：适配器在成功 Configure 之前被调用。
	ErrNotConfigured = errors.New("adapters: adapter not configured")

	// ErrConfig：AdapterConfig 不满足适配器自身约束（缺必填参数、
	// 沙箱/隔离约束不满足等），Configure 期拒绝装配。
	ErrConfig = errors.New("adapters: invalid adapter configuration")

	// ErrUnknownAdapterType：工厂收到冻结枚举之外的 AdapterType。
	ErrUnknownAdapterType = errors.New("adapters: unknown adapter type")
)
