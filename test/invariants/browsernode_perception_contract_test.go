package invariants

import (
	"strings"
	"testing"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/dynamicpb"
)

func TestBrowserNodePerceptionAdditiveFieldNumbers(t *testing.T) {
	tests := []struct {
		message protoreflect.MessageDescriptor
		fields  map[protoreflect.Name]protoreflect.FieldNumber
	}{
		{(&browsernode.ElementRef{}).ProtoReflect().Descriptor(), map[protoreflect.Name]protoreflect.FieldNumber{"id": 1, "snapshot_id": 2, "epoch": 3, "source_channels": 4}},
		{(&browsernode.AxNode{}).ProtoReflect().Descriptor(), map[protoreflect.Name]protoreflect.FieldNumber{"ref": 1, "role": 2, "name": 3, "box": 4, "snapshot_id": 5, "epoch": 6}},
		{(&browsernode.MultimodalSnapshot{}).ProtoReflect().Descriptor(), map[protoreflect.Name]protoreflect.FieldNumber{"ax_tree": 1, "screenshot": 2, "dom_summary": 3, "ocr": 4, "network": 5, "page_state": 6}},
		{(&browsernode.ExtractRequest{}).ProtoReflect().Descriptor(), map[protoreflect.Name]protoreflect.FieldNumber{"session": 1, "page": 2, "schema": 3, "snapshot_id": 4, "epoch": 5}},
		{(&browsernode.ExtractResponse{}).ProtoReflect().Descriptor(), map[protoreflect.Name]protoreflect.FieldNumber{"data": 1, "status": 2, "diagnostics": 3, "provenance": 4, "page_state": 5}},
	}
	for _, tt := range tests {
		for name, want := range tt.fields {
			field := tt.message.Fields().ByName(name)
			if field == nil || field.Number() != want {
				t.Errorf("%s.%s field number=%v, want %d", tt.message.Name(), name, field, want)
			}
		}
	}
}

func TestPerceptionMessagesContainNoSecretPayloadFields(t *testing.T) {
	messages := []protoreflect.MessageDescriptor{
		(&browsernode.PageState{}).ProtoReflect().Descriptor(),
		(&browsernode.SnapshotChannelStatus{}).ProtoReflect().Descriptor(),
		(&browsernode.PageBlocker{}).ProtoReflect().Descriptor(),
		(&browsernode.ModalSignal{}).ProtoReflect().Descriptor(),
		(&browsernode.PageConflict{}).ProtoReflect().Descriptor(),
		(&browsernode.CandidateSafetySummary{}).ProtoReflect().Descriptor(),
		(&browsernode.ExtractionDiagnostic{}).ProtoReflect().Descriptor(),
		(&browsernode.FieldProvenance{}).ProtoReflect().Descriptor(),
	}
	banned := []string{"cookie", "authorization", "header", "password", "token", "secret", "body", "input_value", "dom_data", "screenshot_data"}
	for _, message := range messages {
		for i := 0; i < message.Fields().Len(); i++ {
			name := strings.ToLower(string(message.Fields().Get(i).Name()))
			for _, fragment := range banned {
				if strings.Contains(name, fragment) {
					t.Errorf("感知消息 %s 出现机密/原文 payload 字段 %s", message.Name(), name)
				}
			}
		}
	}
}

func TestPerceptionEnumZeroValuesAreUnknown(t *testing.T) {
	enums := []protoreflect.EnumDescriptor{
		browsernode.PageStateStatus(0).Descriptor(),
		browsernode.SnapshotChannelAvailability(0).Descriptor(),
		browsernode.BlockerKind(0).Descriptor(),
		browsernode.PageConflictKind(0).Descriptor(),
		browsernode.CandidateSafety(0).Descriptor(),
		browsernode.CandidateExclusionReason(0).Descriptor(),
		browsernode.ExtractionStatus(0).Descriptor(),
		browsernode.ExtractionDiagnosticCode(0).Descriptor(),
		browsernode.ExtractionSourceKind(0).Descriptor(),
	}
	for _, enum := range enums {
		zero := enum.Values().ByNumber(0)
		if zero == nil || !strings.HasSuffix(string(zero.Name()), "UNKNOWN") {
			t.Errorf("%s zero value=%v, want *_UNKNOWN", enum.Name(), zero)
		}
	}
}

// 新 driver 返回 additive fields 时，旧 client 仍按旧 descriptor 读取既有
// SnapshotResponse.snapshot.dom_summary 与 ExtractResponse.data.json；未知字段被忽略。
func TestOldClientDecodesNewDriverAdditiveFields(t *testing.T) {
	legacy := legacyPerceptionDescriptor(t)

	newSnapshot := &browsernode.SnapshotResponse{Snapshot: &browsernode.MultimodalSnapshot{
		DomSummary: strptr("legacy-dom"),
		PageState:  &browsernode.PageState{Status: browsernode.PageStateStatus_PAGE_STATE_STATUS_READY, SnapshotId: "snap-new", Epoch: 9},
	}}
	assertLegacyField(t, legacy.Messages().ByName("SnapshotResponse"), newSnapshot, []protoreflect.Name{"snapshot", "dom_summary"}, "legacy-dom")

	newExtract := &browsernode.ExtractResponse{
		Data:       &browsernode.StructuredData{Json: `{"title":"real"}`},
		Status:     browsernode.ExtractionStatus_EXTRACTION_STATUS_SUCCEEDED,
		Provenance: []*browsernode.FieldProvenance{{FieldPath: "$.title", SnapshotId: "snap-new", Epoch: 9}},
	}
	assertLegacyField(t, legacy.Messages().ByName("ExtractResponse"), newExtract, []protoreflect.Name{"data", "json"}, `{"title":"real"}`)
}

func assertLegacyField(t *testing.T, descriptor protoreflect.MessageDescriptor, newMessage proto.Message, path []protoreflect.Name, want string) {
	t.Helper()
	raw, err := proto.Marshal(newMessage)
	if err != nil {
		t.Fatal(err)
	}
	legacyMessage := dynamicpb.NewMessage(descriptor)
	if err := proto.Unmarshal(raw, legacyMessage); err != nil {
		t.Fatalf("旧 client 解码 additive wire 失败: %v", err)
	}
	current := legacyMessage.ProtoReflect()
	for i, name := range path {
		field := current.Descriptor().Fields().ByName(name)
		if field == nil {
			t.Fatalf("legacy descriptor 缺字段 %s", name)
		}
		value := current.Get(field)
		if i == len(path)-1 {
			if value.String() != want {
				t.Fatalf("legacy field %v=%q, want %q", path, value.String(), want)
			}
			return
		}
		current = value.Message()
	}
}

func legacyPerceptionDescriptor(t *testing.T) protoreflect.FileDescriptor {
	t.Helper()
	optional := descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL
	stringType := descriptorpb.FieldDescriptorProto_TYPE_STRING
	messageType := descriptorpb.FieldDescriptorProto_TYPE_MESSAGE
	file, err := protodesc.NewFile(&descriptorpb.FileDescriptorProto{
		Name: proto.String("legacy_browsernode.proto"), Package: proto.String("legacy.browsernode"), Syntax: proto.String("proto3"),
		MessageType: []*descriptorpb.DescriptorProto{
			{Name: proto.String("MultimodalSnapshot"), Field: []*descriptorpb.FieldDescriptorProto{{Name: proto.String("dom_summary"), Number: proto.Int32(3), Label: &optional, Type: &stringType}}},
			{Name: proto.String("SnapshotResponse"), Field: []*descriptorpb.FieldDescriptorProto{{Name: proto.String("snapshot"), Number: proto.Int32(1), Label: &optional, Type: &messageType, TypeName: proto.String(".legacy.browsernode.MultimodalSnapshot")}}},
			{Name: proto.String("StructuredData"), Field: []*descriptorpb.FieldDescriptorProto{{Name: proto.String("json"), Number: proto.Int32(1), Label: &optional, Type: &stringType}}},
			{Name: proto.String("ExtractResponse"), Field: []*descriptorpb.FieldDescriptorProto{{Name: proto.String("data"), Number: proto.Int32(1), Label: &optional, Type: &messageType, TypeName: proto.String(".legacy.browsernode.StructuredData")}}},
		},
	}, nil)
	if err != nil {
		t.Fatalf("构造 legacy descriptor: %v", err)
	}
	return file
}

func strptr(value string) *string { return &value }
