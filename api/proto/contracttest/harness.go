// Package contracttest 提供以 BrowserNode 契约为唯一真理源的实现无关契约测试套件。
//
// 套件对 NewHarness 返回的 BrowserNodeClient 编程，绝不 import 或硬编码任何具体
// 驱动（守 I-1）。未来接入真实驱动时，只需提供一个新的 NewHarness（如拨号其 UDS），
// 即可复用同一套件验证其可替换性。
package contracttest

import (
	"testing"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
)

// NewHarness 是被测驱动与契约套件之间的唯一公共句柄接口（shared seam）。
//
// 具体驱动（in-memory fake、未来的 driver-cdp 等）负责把自身以 BrowserNode 服务
// 形态挂起并返回一个已连接的 BrowserNodeClient；清理经 t.Cleanup 注册。
// 套件只经该 client 与被测对象交互，从而对实现无关。
type NewHarness func(t *testing.T) browsernode.BrowserNodeClient
