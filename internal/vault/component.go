// Package vault 是机密治理组件（orchestration-governance tasks 4，I-5 所有者）：
// 加密静态存储（Vault + Store + KeyProvider）、Secret Broker（实现
// interpreter.VaultResolver）、出口脱敏（Redactor）与 OTP/2FA 托管。
// 机密只进 Vault；技能包/日志/留痕只见 %vault:...% 占位。
package vault

import (
	"context"

	"github.com/WW-AI-Lab/Agent-RPA/internal/daemon"
)

// Service 是 vault 组件。零参 New() 保持可用（daemon 装配 6.2 之前的占位
// 语义）；装配层经 WithBroker 注入真实 Broker 后对外供给解引用能力。
type Service struct {
	broker *Broker
}

var _ daemon.Component = (*Service)(nil)

// Option 配置 Service。
type Option func(*Service)

// WithBroker 注入 Secret Broker（daemon 装配层使用）。
func WithBroker(b *Broker) Option {
	return func(s *Service) { s.broker = b }
}

// New 创建 vault 组件实例。
func New(opts ...Option) *Service {
	s := &Service{}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// Broker 返回注入的 Secret Broker；未装配时为 nil（interpreter 对 nil
// VaultResolver 有既定语义：占位穿透到传输层）。
func (s *Service) Broker() *Broker { return s.broker }

func (s *Service) Name() string { return "vault" }

func (s *Service) Start(ctx context.Context) error { return nil }

func (s *Service) Stop(ctx context.Context) error { return nil }
