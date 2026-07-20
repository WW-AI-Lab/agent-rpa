package livesite

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

const (
	booksToScrapeURL   = "https://books.toscrape.com/"
	booksPreprobeLimit = 2 << 20
)

// booksFixture 是豆瓣现场触发登录/挑战时的必过回退。目标站明确用于公开
// 爬虫练习，fixture 仍执行与豆瓣完全相同的结晶、回放和取证门槛。
type booksFixture struct {
	targetURL string
}

var _ siteFixture = booksFixture{}

func (booksFixture) ID() string     { return "books-to-scrape" }
func (booksFixture) Domain() string { return "books.toscrape.com" }
func (f booksFixture) TargetURL() string {
	if f.targetURL != "" {
		return f.targetURL
	}
	return booksToScrapeURL
}
func (booksFixture) Optional() bool    { return false }
func (booksFixture) Interactive() bool { return false }

func (f booksFixture) Preprobe(ctx context.Context, client *http.Client) *classifiedError {
	if client == nil {
		return booksEnvironmentSkip("Books to Scrape 预探测 HTTP client 未配置", nil)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.TargetURL(), nil)
	if err != nil {
		return booksEnvironmentSkip("Books to Scrape 预探测请求无效", err)
	}
	req.Header.Set("Accept", "text/html,application/xhtml+xml")
	req.Header.Set("User-Agent", "Agent-RPA live-site acceptance preprobe/1.0")
	probeClient := *client
	probeClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := probeClient.Do(req)
	if err != nil {
		return booksEnvironmentSkip("Books to Scrape 网络不可达", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, booksPreprobeLimit+1))
	if err != nil {
		return booksEnvironmentSkip("读取 Books to Scrape 预探测响应失败", err)
	}
	if len(body) > booksPreprobeLimit {
		return booksEnvironmentSkip("Books to Scrape 预探测响应超过大小上限", nil)
	}
	if marker := booksChallengeMarker(body); marker != "" {
		return booksEnvironmentSkip(fmt.Sprintf("Books to Scrape 命中人机挑战（marker=%q）", marker), nil)
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return booksEnvironmentSkip(fmt.Sprintf("Books to Scrape 返回 HTTP %d", resp.StatusCode), nil)
	}
	if missing := booksMissingStructure(body); len(missing) > 0 {
		return booksEnvironmentSkip("Books to Scrape 结构漂移，缺少 "+strings.Join(missing, ", "), nil)
	}
	return nil
}

func (booksFixture) Interact(context.Context, toolCaller, string, observedPage) *classifiedError {
	return nil
}

func (booksFixture) ExtractionArgs(session string, observed observedPage) map[string]any {
	return map[string]any{
		"session":     session,
		"intent":      "抽取 Books to Scrape 首个商品卡片的书名与价格",
		"result_type": "object",
		"snapshot_id": observed.SnapshotID,
		"epoch":       observed.Epoch,
		"schema": map[string]any{
			"title": map[string]any{
				"locator": map[string]any{"kind": "css", "value": "article.product_pod h3 a", "attr": "title"},
				"type":    "string", "required": true,
			},
			"price": map[string]any{
				"locator": map[string]any{"kind": "css", "value": "article.product_pod .price_color"},
				"type":    "number", "regex": `([0-9]+(?:\.[0-9]+)?)`, "required": true,
			},
		},
	}
}

func (booksFixture) AssertExtraction(raw json.RawMessage) error {
	var payload any
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.UseNumber()
	if err := decoder.Decode(&payload); err != nil {
		return fmt.Errorf("Books to Scrape 抽取结果不是合法 JSON: %w", err)
	}
	if wrapper, ok := payload.(map[string]any); ok {
		if status, exists := wrapper["status"]; exists && status != "succeeded" {
			return fmt.Errorf("Books to Scrape 抽取 status=%v，want succeeded", status)
		}
		payload = wrapper["data"]
	}
	book, ok := payload.(map[string]any)
	if !ok {
		return fmt.Errorf("Books to Scrape 抽取 data=%T，want object", payload)
	}
	title, ok := book["title"].(string)
	if !ok || strings.TrimSpace(title) == "" {
		return fmt.Errorf("Books to Scrape 抽取 title 必须是非空字符串")
	}
	price, ok := book["price"].(json.Number)
	if !ok {
		return fmt.Errorf("Books to Scrape 抽取 price=%T，want number", book["price"])
	}
	value, err := price.Float64()
	if err != nil || value <= 0 {
		return fmt.Errorf("Books to Scrape 抽取 price=%q，want >0", price)
	}
	return nil
}

func booksEnvironmentSkip(reason string, err error) *classifiedError {
	return &classifiedError{Class: classEnvironmentSkip, Reason: reason, Err: err}
}

func booksChallengeMarker(body []byte) string {
	lower := strings.ToLower(string(body))
	for _, marker := range []string{"captcha", "cf-chl-", "verify you are human", "checking your browser", "人机验证", "安全验证"} {
		if strings.Contains(lower, strings.ToLower(marker)) {
			return marker
		}
	}
	return ""
}

func booksMissingStructure(body []byte) []string {
	lower := strings.ToLower(string(body))
	want := []string{"product_pod", "price_color", "all products"}
	missing := make([]string, 0, len(want))
	for _, marker := range want {
		if !strings.Contains(lower, marker) {
			missing = append(missing, marker)
		}
	}
	return missing
}

func TestBooksFixtureContractAndExtractionArgs(t *testing.T) {
	fixture := booksFixture{}
	if err := validatePublicFixture(fixture); err != nil {
		t.Fatalf("Books to Scrape fixture 不符合共享契约: %v", err)
	}
	if fixture.Optional() || fixture.Interactive() {
		t.Fatalf("Books to Scrape fixture 应为必选纯抽取 fixture")
	}
	args := fixture.ExtractionArgs("session-1", observedPage{SnapshotID: "snapshot-3", Epoch: 3})
	if args["result_type"] != "object" || args["snapshot_id"] != "snapshot-3" || args["epoch"] != uint64(3) {
		t.Fatalf("Books to Scrape ExtractionArgs 基础绑定异常: %+v", args)
	}
	schema, ok := args["schema"].(map[string]any)
	if !ok || len(schema) != 2 {
		t.Fatalf("Books to Scrape schema 应仅含 title/price: %#v", args["schema"])
	}
	title := schema["title"].(map[string]any)
	locator := title["locator"].(map[string]any)
	if locator["attr"] != "title" {
		t.Fatalf("书名应读取 a[title] 属性: %#v", locator)
	}
}

func TestBooksPreprobeClassifiesEnvironmentWithoutFollowingRedirects(t *testing.T) {
	stable := `<html><head><title>All products | Books to Scrape</title></head><body><article class="product_pod"><h3><a title="A Book">A Book</a></h3><p class="price_color">£51.77</p></article></body></html>`
	tests := []struct {
		name       string
		status     int
		body       string
		redirect   bool
		wantReason string
	}{
		{name: "stable", status: http.StatusOK, body: stable},
		{name: "challenge", status: http.StatusOK, body: "<html>captcha</html>", wantReason: "人机挑战"},
		{name: "http failure", status: http.StatusServiceUnavailable, body: "unavailable", wantReason: "HTTP 503"},
		{name: "structure drift", status: http.StatusOK, body: "<html>All products</html>", wantReason: "结构漂移"},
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
				w.WriteHeader(tt.status)
				_, _ = io.WriteString(w, tt.body)
			}))
			defer server.Close()
			got := (booksFixture{targetURL: server.URL}).Preprobe(context.Background(), server.Client())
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

func TestBooksExtractionAssertion(t *testing.T) {
	fixture := booksFixture{}
	if err := fixture.AssertExtraction(json.RawMessage(`{"status":"succeeded","data":{"title":"A Light in the Attic","price":51.77}}`)); err != nil {
		t.Fatalf("有效 Books to Scrape 抽取结果被拒绝: %v", err)
	}
	for name, raw := range map[string]string{
		"empty":       `{"status":"succeeded","data":{}}`,
		"blank title": `{"status":"succeeded","data":{"title":" ","price":1}}`,
		"zero price":  `{"status":"succeeded","data":{"title":"Book","price":0}}`,
	} {
		t.Run(name, func(t *testing.T) {
			if err := fixture.AssertExtraction(json.RawMessage(raw)); err == nil {
				t.Fatalf("无效 Books to Scrape 抽取结果应失败: %s", raw)
			}
		})
	}
}
