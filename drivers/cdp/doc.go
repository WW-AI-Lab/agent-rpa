// Package cdp 为 Python 实现的 T2 传输驱动 driver-cdp 提供 Go 侧契约测试
// harness，用于证明架构不变量 I-1：同一套实现无关的契约套件
// （api/proto/contracttest）无需任何改动即可对异种语言驱动通过，驱动可替换。
//
// harness 把 driver-cdp 作为受控子进程拉起（gRPC over UDS），探活成功后
// 返回已连接的 BrowserNodeClient；契约测试本体带 integration build tag，
// 默认 go test ./... 不会启动真实 Chrome。
//
// 运行方式（需先在 drivers/driver-cdp 下建好 .venv 并安装依赖，且本机有
// 真实 Chrome）：
//
//	go test -tags=integration ./drivers/cdp/
package cdp
