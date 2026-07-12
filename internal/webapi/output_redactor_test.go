package webapi

import (
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/internal/vault"
)

func TestOutputRedactorDeepStructAndTokenAccounting(t *testing.T) {
	vaultRedactor := vault.NewRedactor()
	vaultRedactor.Register("%vault:test%", "plain-secret")
	redactor := NewOutputRedactor(vaultRedactor)
	type payload struct {
		TokenCost int64  `json:"token_cost"`
		Message   string `json:"message"`
		Password  string `json:"password"`
	}
	got := redactor.RedactValue(payload{
		TokenCost: 42,
		Message:   "Bearer abc and plain-secret at /Users/demo/private",
		Password:  "unregistered-secret",
	}).(map[string]any)
	if got["token_cost"] != float64(42) {
		t.Fatalf("token_cost was redacted: %#v", got)
	}
	if got["password"] != "[REDACTED]" {
		t.Fatalf("password not redacted: %#v", got)
	}
	if got["message"] == "Bearer abc and plain-secret at /Users/demo/private" {
		t.Fatalf("message not redacted: %#v", got)
	}
}
