// Package adapters 实现 agent-adapters capability：把 cognition 冻结契约面的
// 统一信封翻译成各家 Agent 的调用形态（MCP 工具调用 / HTTP API / CLI gateway /
// inbound 会话反向回调），再把 Agent 输出严格解码归一化为 return_schema 声明的
// 结构化返回并上报 TokenUsage（I-4）。
//
// 包内边界（design D1/Boundaries）：
//   - 只做「翻译 + 传输」：脱敏/能力裁剪/schema 校验/写动作护栏/审计全部在
//     cognition.Router 单点，本包零安全逻辑重复；
//   - 信封渲染与返回解码收敛为单源共享 codec（R10 防碎片化）：厂商适配器
//     只写传输差异，不得私写第二套翻译；
//   - 导出面不含任何第三方类型（MCP SDK 等封装在包内）；
//   - 凭据只以 %vault:...% 占位持有，仅在出站调用构造瞬间经 SecretResolver
//     解析（I-5）；
//   - 无调用边：本包不 import internal/interpreter、internal/selfheal、
//     internal/transport 或任何浏览器驱动库。
package adapters
