package livesite

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
)

const (
	doubanTop250URL   = "https://movie.douban.com/top250"
	doubanPreprobeMax = 2 << 20
)

var doubanClassAttribute = regexp.MustCompile(`(?is)\bclass\s*=\s*["']([^"']*)["']`)

// doubanFixture 只访问豆瓣公开、免登录的 Top250 页面。预探测遇到登录、
// 人机挑战或结构漂移即 fail closed；fixture 不携带登录态，也不尝试绕过挑战。
type doubanFixture struct {
	targetURL string
}

var _ siteFixture = doubanFixture{}

func (doubanFixture) ID() string     { return "douban-top250" }
func (doubanFixture) Domain() string { return "movie.douban.com" }
func (f doubanFixture) TargetURL() string {
	if f.targetURL != "" {
		return f.targetURL
	}
	return doubanTop250URL
}
func (doubanFixture) Optional() bool    { return false }
func (doubanFixture) Interactive() bool { return false }

func (f doubanFixture) Preprobe(ctx context.Context, client *http.Client) *classifiedError {
	if client == nil {
		return doubanEnvironmentSkip("豆瓣 Top250 预探测 HTTP client 未配置", nil)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.TargetURL(), nil)
	if err != nil {
		return doubanEnvironmentSkip("豆瓣 Top250 预探测请求无效", err)
	}
	req.Header.Set("Accept", "text/html,application/xhtml+xml")
	req.Header.Set("User-Agent", "Agent-RPA live-site acceptance preprobe/1.0")

	// 不跟随重定向，保证预探测至多请求一次；登录/挑战重定向直接按环境跳过。
	probeClient := *client
	probeClient.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	resp, err := probeClient.Do(req)
	if err != nil {
		return doubanEnvironmentSkip("豆瓣 Top250 网络不可达", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, doubanPreprobeMax+1))
	if err != nil {
		return doubanEnvironmentSkip("读取豆瓣 Top250 预探测响应失败", err)
	}
	if len(body) > doubanPreprobeMax {
		return doubanEnvironmentSkip("豆瓣 Top250 预探测响应超过大小上限", nil)
	}
	if marker := doubanChallengeMarker(body); marker != "" {
		return doubanEnvironmentSkip(fmt.Sprintf("豆瓣 Top250 命中人机挑战（marker=%q）", marker), nil)
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return doubanEnvironmentSkip(fmt.Sprintf("豆瓣 Top250 返回 HTTP %d", resp.StatusCode), nil)
	}
	if missing := doubanMissingStructure(body); len(missing) > 0 {
		return doubanEnvironmentSkip("豆瓣 Top250 结构漂移，缺少 "+strings.Join(missing, ", "), nil)
	}
	return nil
}

func (doubanFixture) Interact(context.Context, toolCaller, string, observedPage) *classifiedError {
	return nil
}

func (doubanFixture) ExtractionArgs(session string, observed observedPage) map[string]any {
	return map[string]any{
		"session":     session,
		"intent":      "抽取豆瓣电影 Top250 的标题与评分",
		"result_type": "list",
		"scope":       "ol.grid_view > li",
		"snapshot_id": observed.SnapshotID,
		"epoch":       observed.Epoch,
		"schema": map[string]any{
			"title": map[string]any{
				"locator": map[string]any{"kind": "css", "value": ".item .hd .title"},
				"type":    "string", "required": true,
			},
			"rating": map[string]any{
				"locator": map[string]any{"kind": "css", "value": ".item .bd .rating_num"},
				"type":    "number", "regex": `([0-9]+(?:\.[0-9]+)?)`, "required": true,
			},
		},
	}
}

func (doubanFixture) AssertExtraction(raw json.RawMessage) error {
	var payload any
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.UseNumber()
	if err := decoder.Decode(&payload); err != nil {
		return fmt.Errorf("豆瓣抽取结果不是合法 JSON: %w", err)
	}
	if wrapper, ok := payload.(map[string]any); ok {
		if status, exists := wrapper["status"]; exists && status != "succeeded" {
			return fmt.Errorf("豆瓣抽取 status=%v，want succeeded", status)
		}
		payload = wrapper["data"]
	}

	items, ok := payload.([]any)
	if !ok {
		return fmt.Errorf("豆瓣抽取 data=%T，want list", payload)
	}
	if len(items) == 0 {
		return errors.New("豆瓣抽取结果为空")
	}
	for i, item := range items {
		movie, ok := item.(map[string]any)
		if !ok {
			return fmt.Errorf("豆瓣抽取第 %d 项=%T，want object", i, item)
		}
		title, ok := movie["title"].(string)
		if !ok || strings.TrimSpace(title) == "" {
			return fmt.Errorf("豆瓣抽取第 %d 项 title 必须是非空字符串", i)
		}
		rating, ok := movie["rating"].(json.Number)
		if !ok {
			return fmt.Errorf("豆瓣抽取第 %d 项 rating=%T，want number", i, movie["rating"])
		}
		value, err := rating.Float64()
		if err != nil || value <= 0 || value > 10 {
			return fmt.Errorf("豆瓣抽取第 %d 项 rating=%q，want (0,10]", i, rating)
		}
	}
	return nil
}

func doubanEnvironmentSkip(reason string, err error) *classifiedError {
	return &classifiedError{Class: classEnvironmentSkip, Reason: reason, Err: err}
}

func doubanChallengeMarker(body []byte) string {
	lower := strings.ToLower(string(body))
	markers := []string{
		"captcha", "cf-chl-", "geetest", "verify you are human", "checking your browser",
		"请输入验证码", "人机验证", "安全验证", "检测到有异常请求", "sec.douban.com",
	}
	for _, marker := range markers {
		if strings.Contains(lower, strings.ToLower(marker)) {
			return marker
		}
	}
	return ""
}

func doubanMissingStructure(body []byte) []string {
	classes := make(map[string]bool)
	for _, match := range doubanClassAttribute.FindAllSubmatch(body, -1) {
		for _, className := range strings.Fields(string(match[1])) {
			classes[strings.ToLower(className)] = true
		}
	}
	want := []string{"grid_view", "item", "title", "rating_num"}
	missing := make([]string, 0, len(want))
	for _, className := range want {
		if !classes[className] {
			missing = append(missing, "."+className)
		}
	}
	return missing
}

func TestDoubanFixtureContractAndExtractionArgs(t *testing.T) {
	fixture := doubanFixture{}
	if err := validatePublicFixture(fixture); err != nil {
		t.Fatalf("豆瓣 fixture 不符合共享契约: %v", err)
	}
	if fixture.Optional() || fixture.Interactive() {
		t.Fatalf("豆瓣 fixture 应为必选纯抽取 fixture: optional=%t interactive=%t", fixture.Optional(), fixture.Interactive())
	}
	if err := fixture.Interact(context.Background(), nil, "session-1", observedPage{}); err != nil {
		t.Fatalf("纯抽取 fixture 不应产生交互: %v", err)
	}

	args := fixture.ExtractionArgs("session-1", observedPage{SnapshotID: "snapshot-7", Epoch: 7})
	if args["session"] != "session-1" || args["result_type"] != "list" || args["scope"] != "ol.grid_view > li" ||
		args["snapshot_id"] != "snapshot-7" || args["epoch"] != uint64(7) {
		t.Fatalf("豆瓣 ExtractionArgs 基础绑定异常: %+v", args)
	}
	schema, ok := args["schema"].(map[string]any)
	if !ok || len(schema) != 2 {
		t.Fatalf("豆瓣 schema 应仅含 title/rating: %#v", args["schema"])
	}
	for _, field := range []string{"title", "rating"} {
		definition, ok := schema[field].(map[string]any)
		if !ok || definition["required"] != true {
			t.Fatalf("豆瓣 schema.%s 必须存在且 required=true: %#v", field, schema[field])
		}
	}
}

func TestDoubanPreprobeClassifiesEnvironmentWithoutFollowingRedirects(t *testing.T) {
	stable := `<html><body><ol class="grid_view"><li><div class="item"><span class="title">电影</span><span class="rating_num">9.6</span></div></li></ol></body></html>`
	tests := []struct {
		name       string
		status     int
		body       string
		redirect   bool
		wantReason string
	}{
		{name: "stable", status: http.StatusOK, body: stable},
		{name: "challenge", status: http.StatusOK, body: `<html><body>人机验证</body></html>`, wantReason: "人机挑战"},
		{name: "http failure", status: http.StatusServiceUnavailable, body: "unavailable", wantReason: "HTTP 503"},
		{name: "structure drift", status: http.StatusOK, body: `<html><body><main>新版页面</main></body></html>`, wantReason: "结构漂移"},
		{name: "redirect", redirect: true, wantReason: "HTTP 302"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				if tt.redirect {
					http.Redirect(w, r, "/challenge", http.StatusFound)
					return
				}
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				w.WriteHeader(tt.status)
				_, _ = io.WriteString(w, tt.body)
			}))
			defer server.Close()

			got := (doubanFixture{targetURL: server.URL}).Preprobe(context.Background(), server.Client())
			if tt.wantReason == "" {
				if got != nil {
					t.Fatalf("稳定页面预探测失败: %v", got)
				}
			} else if got == nil || got.Class != classEnvironmentSkip || !strings.Contains(got.Reason, tt.wantReason) {
				t.Fatalf("预探测分类=%v，want environment-skip reason contains %q", got, tt.wantReason)
			}
			if got := requests.Load(); got != 1 {
				t.Fatalf("低频预探测请求数=%d，want 1", got)
			}
		})
	}
}

type doubanRoundTripFunc func(*http.Request) (*http.Response, error)

func (f doubanRoundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestDoubanPreprobeClassifiesNetworkFailure(t *testing.T) {
	client := &http.Client{Transport: doubanRoundTripFunc(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("offline")
	})}
	got := (doubanFixture{}).Preprobe(context.Background(), client)
	if got == nil || got.Class != classEnvironmentSkip || !strings.Contains(got.Reason, "网络不可达") || got.Err == nil {
		t.Fatalf("网络错误分类=%v，want environment-skip with cause", got)
	}
}

func TestDoubanAssertExtraction(t *testing.T) {
	fixture := doubanFixture{}
	tests := []struct {
		name    string
		raw     string
		wantErr string
	}{
		{name: "wrapped result", raw: `{"status":"succeeded","data":[{"title":"肖申克的救赎","rating":9.7}]}`},
		{name: "direct data", raw: `[{"title":"霸王别姬","rating":9.6}]`},
		{name: "empty", raw: `{"status":"succeeded","data":[]}`, wantErr: "为空"},
		{name: "wrong status", raw: `{"status":"partial","data":[{"title":"电影","rating":9.0}]}`, wantErr: "want succeeded"},
		{name: "blank title", raw: `[{"title":" ","rating":9.0}]`, wantErr: "title"},
		{name: "string rating", raw: `[{"title":"电影","rating":"9.0"}]`, wantErr: "want number"},
		{name: "rating out of range", raw: `[{"title":"电影","rating":11}]`, wantErr: "want (0,10]"},
		{name: "invalid JSON", raw: `{`, wantErr: "合法 JSON"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := fixture.AssertExtraction(json.RawMessage(tt.raw))
			if tt.wantErr == "" && err != nil {
				t.Fatalf("合法抽取结果被拒绝: %v", err)
			}
			if tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)) {
				t.Fatalf("AssertExtraction error=%v，want contains %q", err, tt.wantErr)
			}
		})
	}
}
