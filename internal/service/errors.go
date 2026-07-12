// errors.go 定义服务化装配的结构化错误类型（tasks 1.1）：调用方可用
// errors.Is/As 区分准入拒绝、节点缺失、配置非法等失败类别。
package service

import (
	"errors"
	"fmt"
)

// ErrNodeNotFound：目标节点未注册。
var ErrNodeNotFound = errors.New("service: node not registered")

// ErrNoEligibleNode：无形状一致且心跳存活的可调度节点。
var ErrNoEligibleNode = errors.New("service: no shape-coherent healthy node available")

// ErrInvalidConfig：service 段配置非法（启动期快速失败，不留到运行期）。
var ErrInvalidConfig = errors.New("service: invalid service config")

// ErrMTLSRequired：远程暴露缺少 mTLS（inbound 远程承载必须叠加 mTLS，
// spec「inbound 接口远程承载演进」）。
var ErrMTLSRequired = errors.New("service: remote exposure requires mTLS")

// AdmissionError 是形状一致性准入门的结构化拒绝（守 I-3/R7）：
// 携带节点与原因，供观测/审计定位被拒节点。
type AdmissionError struct {
	Node   NodeID
	Reason string
}

func (e *AdmissionError) Error() string {
	return fmt.Sprintf("service: 节点 %s 未通过形状一致性准入门：%s", e.Node, e.Reason)
}

// IsAdmissionRejected 报告 err 是否为准入门拒绝。
func IsAdmissionRejected(err error) bool {
	var ae *AdmissionError
	return errors.As(err, &ae)
}
