// factory.go 是 daemon 装配层注入行为合成本体的接缝（change 任务 5.2，design D1）。
//
// M1 冻结的 NewInterpreter(synth, ...) 在 synth==nil 时回落 placeholderSynthesizer。
// 生产回放路径按会话身份构造解释器时，经本工厂用 internal/behavior 合成器替换占位
// 成为生产合成器——不改解释器主体与 BehaviorSynthesizer 接口签名，synth.go 占位保留
// 为兜底/测试默认（撤下本工厂即回 M1 占位语义，回滚零成本，见 tasks 7.8）。
//
// 身份是每 Run 的（会话经 profile 库解析出 (profile, seed)），故注入是"按身份构造
// 解释器"的每 Run 工厂，而非 daemon 启动期单例——与 vault/self-heal 的注入项同样在
// 回放调用点装配（本仓库既有惯例）。
package behavior

import "github.com/WW-AI-Lab/Agent-RPA/internal/interpreter"

// NewInterpreter 以身份构造注入了行为合成本体的生产解释器。opts 透传解释器既有
// 可注入项（WithVaultResolver/WithSelfHealHook/WithClock），synthOpts 配置行为
// 合成器（WithStyleSource/WithRandSeed/WithSleep）。
func NewInterpreter(id Identity, opts []interpreter.Option, synthOpts ...Option) *interpreter.Interpreter {
	return interpreter.NewInterpreter(New(id, synthOpts...), opts...)
}
