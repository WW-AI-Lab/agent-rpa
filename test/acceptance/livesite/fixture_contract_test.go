package livesite

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

type resultClass string

const (
	classPass                resultClass = "pass"
	classEnvironmentSkip     resultClass = "environment-skip"
	classCapabilityFailure   resultClass = "capability-failure"
	classBlockedByDependency resultClass = "blocked-by-dependency"
)

type classifiedError struct {
	Class  resultClass
	Reason string
	Err    error
}

func (e *classifiedError) Error() string {
	if e.Err != nil {
		return fmt.Sprintf("%s: %s: %v", e.Class, e.Reason, e.Err)
	}
	return fmt.Sprintf("%s: %s", e.Class, e.Reason)
}

type observedPage struct {
	SnapshotID     string           `json:"snapshot_id"`
	Epoch          uint64           `json:"epoch"`
	Status         string           `json:"status"`
	Blocked        bool             `json:"blocked"`
	PrimaryReason  string           `json:"primary_reason"`
	SafeCandidates []map[string]any `json:"safe_candidates"`
}

// UnmarshalJSON 兼容 proto JSON 将 uint64 编码为字符串的标准形式，同时保留
// 单元测试和非 proto 调用方使用 JSON number 的能力。
func (p *observedPage) UnmarshalJSON(data []byte) error {
	var wire struct {
		SnapshotID     string           `json:"snapshot_id"`
		Epoch          json.RawMessage  `json:"epoch"`
		Status         string           `json:"status"`
		Blocked        bool             `json:"blocked"`
		PrimaryReason  string           `json:"primary_reason"`
		SafeCandidates []map[string]any `json:"safe_candidates"`
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	var epoch uint64
	if len(wire.Epoch) > 0 && string(wire.Epoch) != "null" {
		if wire.Epoch[0] == '"' {
			var encoded string
			if err := json.Unmarshal(wire.Epoch, &encoded); err != nil {
				return fmt.Errorf("epoch string: %w", err)
			}
			parsed, err := strconv.ParseUint(encoded, 10, 64)
			if err != nil {
				return fmt.Errorf("epoch %q: %w", encoded, err)
			}
			epoch = parsed
		} else if err := json.Unmarshal(wire.Epoch, &epoch); err != nil {
			return fmt.Errorf("epoch number: %w", err)
		}
	}
	*p = observedPage{
		SnapshotID: wire.SnapshotID, Epoch: epoch, Status: wire.Status,
		Blocked: wire.Blocked, PrimaryReason: wire.PrimaryReason, SafeCandidates: wire.SafeCandidates,
	}
	return nil
}

type toolCaller interface {
	Call(context.Context, string, map[string]any) (json.RawMessage, *classifiedError)
}

// siteFixture 冻结首版 fixture 交界：新增站点只实现本接口，不修改主链骨架。
type siteFixture interface {
	ID() string
	Domain() string
	TargetURL() string
	Optional() bool
	Interactive() bool
	Preprobe(context.Context, *http.Client) *classifiedError
	Interact(context.Context, toolCaller, string, observedPage) *classifiedError
	ExtractionArgs(session string, observed observedPage) map[string]any
	AssertExtraction(json.RawMessage) error
}

func validatePublicFixture(f siteFixture) error {
	parsed, err := url.Parse(f.TargetURL())
	if err != nil {
		return fmt.Errorf("target URL: %w", err)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return fmt.Errorf("fixture %s 仅允许 http:// 或 https://", f.ID())
	}
	if parsed.Hostname() == "" || !strings.EqualFold(parsed.Hostname(), f.Domain()) {
		return fmt.Errorf("fixture %s domain=%s 与 target=%s 不一致", f.ID(), f.Domain(), parsed.Hostname())
	}
	if parsed.User != nil {
		return fmt.Errorf("fixture %s URL 禁止携带凭据", f.ID())
	}
	return nil
}

// placeholderDoubanFixture 只用于共享契约冻结期的编译检查；完整 fixture 在
// fixture_douban_test.go 中实现，不把站点细节塞回骨架。
type placeholderDoubanFixture struct{}

func (placeholderDoubanFixture) ID() string        { return "douban-placeholder" }
func (placeholderDoubanFixture) Domain() string    { return "movie.douban.com" }
func (placeholderDoubanFixture) TargetURL() string { return "https://movie.douban.com/top250" }
func (placeholderDoubanFixture) Optional() bool    { return false }
func (placeholderDoubanFixture) Interactive() bool { return false }
func (placeholderDoubanFixture) Preprobe(context.Context, *http.Client) *classifiedError {
	return nil
}
func (placeholderDoubanFixture) Interact(context.Context, toolCaller, string, observedPage) *classifiedError {
	return nil
}
func (placeholderDoubanFixture) ExtractionArgs(string, observedPage) map[string]any {
	return map[string]any{}
}
func (placeholderDoubanFixture) AssertExtraction(json.RawMessage) error { return nil }

func TestFixtureContractRejectsNonHTTPAndCredentials(t *testing.T) {
	if err := validatePublicFixture(placeholderDoubanFixture{}); err != nil {
		t.Fatalf("豆瓣占位 fixture 不符合共享契约: %v", err)
	}
}

func TestObservedPageAcceptsProtoJSONStringEpoch(t *testing.T) {
	for _, raw := range []string{`{"snapshot_id":"s1","epoch":"7","status":"ready"}`, `{"snapshot_id":"s1","epoch":7,"status":"ready"}`} {
		var page observedPage
		if err := json.Unmarshal([]byte(raw), &page); err != nil {
			t.Fatalf("observedPage 解码失败: %v", err)
		}
		if page.SnapshotID != "s1" || page.Epoch != 7 || page.Status != "ready" {
			t.Fatalf("observedPage 解码结果异常: %+v", page)
		}
	}
}
