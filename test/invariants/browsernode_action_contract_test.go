package invariants

import (
	"strings"
	"testing"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/internal/actionexec"
	"google.golang.org/protobuf/reflect/protoreflect"
)

func TestBrowserNodeSemanticActionContractShape(t *testing.T) {
	file := browsernode.File_browsernode_proto
	service := file.Services().ByName("BrowserNode")
	if service == nil || service.Methods().Len() != 14 {
		t.Fatalf("BrowserNode RPC 数 = %d, want 14", service.Methods().Len())
	}
	for i := 0; i < service.Methods().Len(); i++ {
		name := string(service.Methods().Get(i).Name())
		if name == "Click" || name == "Type" || name == "Scroll" || name == "MouseMove" || name == "KeyDown" {
			t.Fatalf("契约暴露裸输入 RPC: %s", name)
		}
	}

	assertMessageFields(t, file, "ActionIntent", []protoreflect.Name{
		"action_id", "kind", "expected_snapshot_id", "expected_epoch", "deadline_unix_ms",
		"wait_policy", "postcondition", "select", "scroll", "require_focus", "importance",
	})
	assertMessageFields(t, file, "ActionOutcome", []protoreflect.Name{
		"action_id", "terminal_state", "stages", "expected_epoch", "observed_epoch",
		"side_effect_state", "navigation_state", "stability_state", "postcondition_state",
		"error_code", "input_event_count", "input_path", "page_state",
	})
	for _, name := range []protoreflect.Name{"HumanClickRequest", "HumanTypeRequest", "HumanScrollRequest"} {
		assertMessageFields(t, file, name, []protoreflect.Name{"intent"})
	}
	for _, name := range []protoreflect.Name{"HumanClickResponse", "HumanTypeResponse", "HumanScrollResponse"} {
		assertMessageFields(t, file, name, []protoreflect.Name{"outcome"})
	}
	assertMessageFields(t, file, "Caps", []protoreflect.Name{
		"action_epoch", "semantic_select", "semantic_scroll", "action_outcome", "action_input_paths",
	})

	for _, name := range []protoreflect.Name{"ActionIntent", "ActionOutcome", "ActionStage", "ScrollIntent"} {
		message := file.Messages().ByName(name)
		for i := 0; i < message.Fields().Len(); i++ {
			field := strings.ToLower(string(message.Fields().Get(i).Name()))
			for _, banned := range []string{"trajectory", "frame", "coordinate_sequence", "event_timing", "secret", "password", "text"} {
				if strings.Contains(field, banned) {
					t.Fatalf("%s 含禁止的逐帧/机密字段 %s", name, field)
				}
			}
		}
	}
}

func TestLegacyActionResponsesCannotBecomeSuccess(t *testing.T) {
	for _, tc := range []struct {
		name    string
		outcome *browsernode.ActionOutcome
	}{
		{name: "missing outcome", outcome: nil},
		{name: "zero-value outcome", outcome: &browsernode.ActionOutcome{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := actionexec.NormalizeOutcome(tc.outcome, "legacy-action", 11)
			if !got.GetDegraded() || actionexec.Successful(got) ||
				got.GetTerminalState() == browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_STABLE ||
				got.GetTerminalState() == browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_ASSERTED {
				t.Fatalf("旧 driver 响应被乐观提升: %+v", got)
			}
		})
	}
}

func assertMessageFields(t *testing.T, file protoreflect.FileDescriptor, messageName protoreflect.Name, fields []protoreflect.Name) {
	t.Helper()
	message := file.Messages().ByName(messageName)
	if message == nil {
		t.Fatalf("缺少 message %s", messageName)
	}
	for _, field := range fields {
		if message.Fields().ByName(field) == nil {
			t.Fatalf("%s 缺字段 %s", messageName, field)
		}
	}
}
