// router.go 实现 port.go 冻结的 Router 契约：attached / detached / 无驱动
// 三分支路由，以及「脱敏 → 能力裁剪 → Invoke → schema 校验 → 写动作护栏 →
// 审计」的单点编排。重试与降级策略只收敛在本层（design §Boundaries）：
// 适配器一次失败即降级 human fallback，不做多层重试，避免重试放大。
package cognition

import (
	"context"
	"fmt"
	"time"
)

// router 的全部依赖经构造注入，契约测试可用 stub 离线运行（零网络、零 LLM）。
type router struct {
	registry             AdapterRegistry
	sessions             CallerSessionSource
	sanitizer            Sanitizer
	validator            ReturnValidator
	audit                AuditRecorder
	attachedPreferCaller bool
	defaultHealer        DriverRef
	defaultExplorer      DriverRef
}

var _ Router = (*router)(nil)

// NewRouter 构造路由器。可选依赖允许 nil：sessions 为 nil 等效全部请求按
// detached 处理；sanitizer 为 nil 跳过脱敏；validator 为 nil 跳过 schema
// 校验——仅限测试装配，生产必须传入，否则违反 design 决策 2 的强制校验；
// audit 为 nil 不记录（同样仅限测试）。
func NewRouter(
	registry AdapterRegistry,
	sessions CallerSessionSource,
	sanitizer Sanitizer,
	validator ReturnValidator,
	audit AuditRecorder,
	attachedPreferCaller bool,
	defaultHealer DriverRef,
	defaultExplorer DriverRef,
) Router {
	return &router{
		registry:             registry,
		sessions:             sessions,
		sanitizer:            sanitizer,
		validator:            validator,
		audit:                audit,
		attachedPreferCaller: attachedPreferCaller,
		defaultHealer:        defaultHealer,
		defaultExplorer:      defaultExplorer,
	}
}

func (r *router) Dispatch(ctx context.Context, env *Envelope) (*Result, error) {
	if err := validateDispatchEnvelope(env); err != nil {
		return nil, err
	}

	// 浅拷贝：预算注入、脱敏、能力裁剪都发生在副本上，
	// 调用方持有的 Envelope 不得被本层改写。
	work := *env

	target, model, budget := r.route(&work)

	// 预算护栏来自驱动配置；调用方显式设置（非零）时以调用方为准。
	if work.Constraints.BudgetTokens == 0 && budget > 0 {
		work.Constraints.BudgetTokens = budget
	}

	if r.sanitizer != nil && work.MultimodalCtx != nil {
		work.MultimodalCtx = r.sanitizer.Sanitize(work.MultimodalCtx)
	}

	if target == "" {
		return r.escalate(ctx, &work, model,
			fmt.Errorf("no driver configured for %s request: %w", work.RequestType, ErrNoAdapter))
	}
	adapter, ok := r.registry.Resolve(target)
	if !ok {
		return r.escalate(ctx, &work, model,
			fmt.Errorf("adapter %q not registered: %w", target, ErrNoAdapter))
	}
	if target == HumanAdapterName {
		// 配置把默认驱动显式指到 human 时，与降级共用同一条 needs-human
		// 路径，避免「无驱动」与「有驱动」出现第二套代码路径（design：兜底形态）。
		return r.invokeHuman(ctx, &work, adapter, "routed to human fallback by configuration")
	}

	caps := adapter.Capabilities()
	if !caps.StructuredOutput {
		// 六种返回类型全部要求结构化输出：能力不满足即拒选并降级，
		// 不让适配器先尝试再失败（design 决策 4：拒选须可审计）。
		cause := fmt.Errorf("adapter %q lacks structured_output: %w", target, ErrAdapterIncapable)
		r.record(newRouterAuditEntry(&work, target, model, TokenUsage{}, 0, true, false, cause.Error()))
		return r.escalate(ctx, &work, model, cause)
	}
	invokeEnv := trimEnvelopeForCaps(&work, caps)

	start := time.Now()
	res, err := adapter.Invoke(ctx, invokeEnv)
	elapsed := time.Since(start)
	if err != nil {
		r.record(newRouterAuditEntry(&work, target, model, TokenUsage{}, elapsed, true, false, err.Error()))
		return r.escalate(ctx, &work, model,
			fmt.Errorf("adapter %q invoke failed: %w", target, err))
	}
	if res == nil {
		res = &Result{}
	}
	if res.Model == "" {
		// detached 生效模型 = DriverRef.Model（缺省 DefaultModel）；
		// attached 无驱动配置（model 为空），以适配器自报为准。
		res.Model = model
	}

	if !res.NeedsHuman && r.validator != nil {
		if verr := r.validator.Validate(work.ReturnSchema, res.Value); verr != nil {
			r.record(newRouterAuditEntry(&work, target, res.Model, res.Usage, elapsed, false, false, verr.Error()))
			// 校验失败视为该次认知失败并降级人工，不做自由文本兜底（design 决策 2）。
			return r.escalate(ctx, &work, model,
				fmt.Errorf("adapter %q return rejected (%v): %w", target, verr, ErrSchemaViolation))
		}
	}

	if !work.Constraints.AllowWriteActions {
		if hit, detail := detectWriteAction(res.Value); hit {
			// 取舍：拦截返回 (result, nil) 且 NeedsHuman=true，而非返回错误——
			// 与 human fallback 的 needs-human 结果语义保持一致，调用方只凭
			// NeedsHuman 一个信号即可区分「可执行返回」与「待人工返回」；
			// ErrWriteActionBlocked 语义经 Escalation.Reason 与审计 Err 承载。
			// Value 置 nil，从类型上杜绝被拦截的写动作建议被调用方误执行。
			blocked := fmt.Errorf("%w: %s", ErrWriteActionBlocked, detail)
			res.Value = nil
			res.NeedsHuman = true
			res.Escalation = &EscalationEvent{
				RunID:       work.RunID,
				RequestType: work.RequestType,
				Reason:      blocked.Error(),
				At:          time.Now(),
			}
			r.record(newRouterAuditEntry(&work, target, res.Model, res.Usage, elapsed, true, true, blocked.Error()))
			return res, nil
		}
	}

	r.record(newRouterAuditEntry(&work, target, res.Model, res.Usage, elapsed, true, res.NeedsHuman, ""))
	return res, nil
}

// route 决定目标适配器：attached 优先回发起 Agent（配置开启且会话在场）；
// 否则按请求类别取 detached 默认驱动。model/budget 只对 detached 有意义——
// attached 的模型与预算由发起 Agent 会话自身决定，不套用驱动配置。
func (r *router) route(env *Envelope) (target, model string, budget int64) {
	if r.attachedPreferCaller && r.sessions != nil {
		if s, ok := r.sessions.SessionForRun(env.RunID); ok && s.Present {
			return s.AdapterName, "", 0
		}
	}
	ref := r.defaultExplorer
	if env.RequestType.Category() == CategoryHealer {
		ref = r.defaultHealer
	}
	model = ref.Model
	if model == "" {
		model = DefaultModel
	}
	return ref.Adapter, model, ref.BudgetTokens
}

// escalate 把请求降级到 human fallback；连 human 都未注册时才返回错误
// （包装 ErrNoAdapter）——这是路由器唯一给不出 needs-human 结果的情形。
func (r *router) escalate(ctx context.Context, env *Envelope, model string, cause error) (*Result, error) {
	human, ok := r.registry.Resolve(HumanAdapterName)
	if !ok {
		err := fmt.Errorf("human fallback unavailable after %v: %w", cause, ErrNoAdapter)
		r.record(newRouterAuditEntry(env, HumanAdapterName, model, TokenUsage{}, 0, true, true, err.Error()))
		return nil, err
	}
	return r.invokeHuman(ctx, env, human, cause.Error())
}

// invokeHuman 调用 human fallback 并统一补全 needs-human 语义。
// human 适配器不做能力检查与 schema 校验：它是降级终点，返回本就无 Value。
func (r *router) invokeHuman(ctx context.Context, env *Envelope, human Adapter, reason string) (*Result, error) {
	start := time.Now()
	res, err := human.Invoke(ctx, env)
	elapsed := time.Since(start)
	if err != nil {
		r.record(newRouterAuditEntry(env, HumanAdapterName, "", TokenUsage{}, elapsed, true, true, err.Error()))
		return nil, fmt.Errorf("human fallback invoke failed: %w", err)
	}
	if res == nil {
		res = &Result{}
	}
	res.NeedsHuman = true
	if res.Escalation == nil {
		res.Escalation = &EscalationEvent{
			RunID:       env.RunID,
			RequestType: env.RequestType,
			Reason:      reason,
			At:          time.Now(),
		}
	}
	// Err 记录降级原因：human 调用本身成功，但整次认知请求未获自动结果，
	// 审计链需要能解释「为何落到人工」。
	r.record(newRouterAuditEntry(env, HumanAdapterName, res.Model, res.Usage, elapsed, true, true, reason))
	return res, nil
}

func (r *router) record(e AuditEntry) {
	if r.audit != nil {
		r.audit.Record(e)
	}
}

// newRouterAuditEntry 组装审计条目。SchemaValid 只在校验实际执行且失败时
// 为 false；未执行校验（needs-human、validator 缺省）视为未违反。
func newRouterAuditEntry(env *Envelope, adapterName, model string, usage TokenUsage, elapsed time.Duration, schemaValid, needsHuman bool, errText string) AuditEntry {
	return AuditEntry{
		AdapterName: adapterName,
		Model:       model,
		Usage:       usage,
		Elapsed:     elapsed,
		RequestType: env.RequestType,
		RunID:       env.RunID,
		SchemaValid: schemaValid,
		NeedsHuman:  needsHuman,
		Err:         errText,
	}
}

// validateDispatchEnvelope 校验信封基本形状。此处失败属调用方编程错误，
// 请求从未出站，因此不产生审计条目。
func validateDispatchEnvelope(env *Envelope) error {
	if env == nil {
		return fmt.Errorf("nil envelope: %w", ErrInvalidEnvelope)
	}
	expected := env.RequestType.ExpectedSchema()
	if expected == "" {
		return fmt.Errorf("unknown request_type %q: %w", env.RequestType, ErrInvalidEnvelope)
	}
	if env.ReturnSchema != expected {
		return fmt.Errorf("return_schema %q does not match request_type %q (expect %q): %w",
			env.ReturnSchema, env.RequestType, expected, ErrInvalidEnvelope)
	}
	return validateEnvelopePayload(env)
}

// validateEnvelopePayload 在运行期镜像 proto oneof 语义（架构验证 6.1 的
// 跟进项 D-9）：Go 结构体无法静态保证六个 payload 指针互斥，
// 出站前必须拒绝「多 payload」与「payload 与 request_type 错位」的信封。
func validateEnvelopePayload(env *Envelope) error {
	set := map[RequestType]bool{
		RequestPlan:              env.Plan != nil,
		RequestDecideStep:        env.DecideStep != nil,
		RequestRelocate:          env.Relocate != nil,
		RequestRepairSubflow:     env.RepairSubflow != nil,
		RequestValidate:          env.Validate != nil,
		RequestAssistCrystallize: env.AssistCrystallize != nil,
	}
	for rt, present := range set {
		if present && rt != env.RequestType {
			return fmt.Errorf("payload %q present but request_type is %q: %w",
				rt, env.RequestType, ErrInvalidEnvelope)
		}
	}
	// payload 缺失不视为错误：部分请求（如仅凭 multimodal_ctx 的 validate）
	// 可以只靠公共字段表达，oneof 在 proto 中同样允许为空。
	return nil
}
