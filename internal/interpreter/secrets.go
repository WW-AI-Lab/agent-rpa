// secrets.go 实现 %vault:...% 机密解引用（tasks 2.3，spec「入口变量绑定与
// Vault 解引用」）：入口一次性把 io.secrets 声明的全部机密经 VaultResolver
// 解引用进 RunContext 运行内存（Secret 包装，出口只见占位），回放结束由
// RunContext.Close 清零（I-5）。
//
// 未注入 VaultResolver 时不解引用：机密占位以 secret_ref 形态穿透到传输层
// （synth.go），由驱动侧解引用——两条路径明文都不出现在解释器出口。
package interpreter

import (
	"context"
	"fmt"
)

// derefSecrets 解引用技能包声明的全部机密到运行内存。
// 解引用失败即中止（缺机密的回放注定失败，尽早诚实报错），错误信息只含
// 占位引用，不含任何明文。
func (e *engine) derefSecrets(ctx context.Context) error {
	if e.ip.vault == nil || len(e.pkg.IO.Secrets) == 0 {
		return nil
	}
	for _, ref := range e.pkg.IO.Secrets {
		plaintext, err := e.ip.vault.Resolve(ctx, ref)
		if err != nil {
			return fmt.Errorf("interpreter: 机密 %s 解引用失败: %w", ref, err)
		}
		e.rc.StoreSecret(ref, plaintext)
	}
	return nil
}
