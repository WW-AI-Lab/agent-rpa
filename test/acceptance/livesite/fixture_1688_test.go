package livesite

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

type site1688Fixture struct{ keyword string }

func init() { registerOptionalLiveSiteFixture(newSite1688Fixture("工业轴承")) }
func newSite1688Fixture(keyword string) site1688Fixture {
	if keyword = strings.TrimSpace(keyword); keyword == "" {
		keyword = "机械键盘"
	}
	return site1688Fixture{keyword: keyword}
}
func (site1688Fixture) ID() string        { return "1688-search" }
func (site1688Fixture) Domain() string    { return "www.1688.com" }
func (site1688Fixture) TargetURL() string { return "https://www.1688.com/" }
func (site1688Fixture) Optional() bool    { return true }
func (site1688Fixture) Interactive() bool { return true }
func (f site1688Fixture) IntentParams() map[string]string {
	return map[string]string{"keyword": f.keyword}
}
func (f site1688Fixture) ReplayInputs() map[string]any {
	return map[string]any{"keyword": f.keyword + " 配件"}
}
func (f site1688Fixture) Preprobe(ctx context.Context, client *http.Client) *classifiedError {
	if client == nil {
		return env1688("预探测 HTTP client 未提供", nil)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.TargetURL(), nil)
	if err != nil {
		return cap1688("构造预探测请求失败", err)
	}
	probe := *client
	probe.Jar = nil // 禁止继承本机登录态。
	probe.CheckRedirect = func(next *http.Request, via []*http.Request) error {
		if len(via) >= 5 || !public1688URL(next.URL) || gated1688URL(next.URL) {
			return http.ErrUseLastResponse
		}
		return nil
	}
	resp, err := probe.Do(req)
	if err != nil {
		return env1688("公开页面不可达", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || gated1688URL(resp.Request.URL) {
		return env1688(fmt.Sprintf("公开入口不可用或被门控（HTTP %d）", resp.StatusCode), nil)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	if err != nil {
		return env1688("读取公开入口失败", err)
	}
	text := strings.ToLower(string(body))
	if contains1688(text, "请登录后继续", "安全验证", "人机验证", "滑块验证", "captcha", "verify you are human") {
		return env1688("公开入口命中登录或人机挑战", nil)
	}
	if !contains1688(text, "搜索", "找货", "offer_search", "search") {
		return env1688("公开页面搜索结构漂移", nil)
	}
	return nil
}
func (f site1688Fixture) Interact(ctx context.Context, caller toolCaller, session string, page observedPage) *classifiedError {
	if caller == nil || strings.TrimSpace(session) == "" {
		return cap1688("tool caller 或 session 未提供", nil)
	}
	if stop := guard1688Page(page); stop != nil {
		return stop
	}
	input, stop := pick1688(page, searchInput1688)
	if stop != nil {
		return stop
	}
	_, callErr := caller.Call(ctx, "act", map[string]any{
		"session": session, "action": "type", "action_id": fmt.Sprintf("1688-type-%d", page.Epoch),
		"snapshot_id": page.SnapshotID, "epoch": page.Epoch, "ref": input, "text": f.keyword,
		"intent": "输入公开商品搜索关键词",
	})
	if callErr != nil {
		return callErr
	}
	raw, callErr := caller.Call(ctx, "observe", map[string]any{"session": session, "channels": []any{"ax", "dom"}})
	if callErr != nil {
		return callErr
	}
	var post struct {
		Page observedPage     `json:"page_state"`
		Safe []map[string]any `json:"safe_candidates"`
	}
	if err := json.Unmarshal(raw, &post); err != nil {
		return cap1688("type 后 observe 结果无效", err)
	}
	post.Page.SafeCandidates = post.Safe
	if stop := guard1688Page(post.Page); stop != nil {
		return stop
	}
	submit, stop := pick1688(post.Page, searchSubmit1688)
	if stop != nil {
		return stop
	}
	_, callErr = caller.Call(ctx, "act", map[string]any{
		"session": session, "action": "click", "action_id": fmt.Sprintf("1688-submit-%d", post.Page.Epoch),
		"snapshot_id": post.Page.SnapshotID, "epoch": post.Page.Epoch, "ref": submit,
		"intent": "提交公开商品搜索", "wait_policy": map[string]any{"until": "domcontentloaded", "timeout_ms": 15000},
	})
	return callErr
}
func (site1688Fixture) ExtractionArgs(session string, page observedPage) map[string]any {
	return map[string]any{
		"session": session, "result_type": "list", "snapshot_id": page.SnapshotID, "epoch": page.Epoch,
		"scope":  `[data-tracelog*="offer"], [class*="offer-card"], [class*="offer-item"]`,
		"intent": "抽取公开 1688 商品候选",
		"schema": map[string]any{
			"title":         map[string]any{"locator": map[string]any{"kind": "css", "value": `a[href*="/offer/"]`}, "type": "string", "required": true},
			"offer_url":     map[string]any{"locator": map[string]any{"kind": "css", "value": `a[href*="/offer/"]`}, "type": "string", "attr": "href", "required": true},
			"price_text":    map[string]any{"locator": map[string]any{"kind": "css", "value": `[class*="price"]`}, "type": "string"},
			"supplier_name": map[string]any{"locator": map[string]any{"kind": "css", "value": `[class*="company"], [class*="shop"]`}, "type": "string"},
		},
	}
}
func (site1688Fixture) AssertExtraction(raw json.RawMessage) error {
	var got struct {
		Status string            `json:"status"`
		Data   []map[string]any  `json:"data"`
		Diag   []json.RawMessage `json:"diagnostics"`
		Prov   []struct {
			Path, Snapshot string
			Epoch          uint64
		} `json:"provenance"`
		Page  observedPage `json:"page_state"`
		Token *uint64      `json:"token_cost"`
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		return fmt.Errorf("解码 1688 extraction: %w", err)
	}
	if norm1688(got.Status, "extraction_status_") != "succeeded" || got.Token == nil || *got.Token != 0 || len(got.Diag) != 0 {
		return fmt.Errorf("extraction 状态/计量/诊断无效: status=%q token=%v diagnostics=%d", got.Status, got.Token, len(got.Diag))
	}
	if guard := guard1688Page(got.Page); guard != nil || len(got.Data) == 0 {
		return fmt.Errorf("extraction PageState 不可信或候选为空: page=%+v", got.Page)
	}
	for i, item := range got.Data {
		title, _ := item["title"].(string)
		href, _ := item["offer_url"].(string)
		parsed, err := url.Parse(strings.TrimSpace(href))
		if err == nil && !parsed.IsAbs() {
			parsed = (&url.URL{Scheme: "https", Host: "www.1688.com"}).ResolveReference(parsed)
		}
		if strings.TrimSpace(title) == "" || err != nil || !public1688URL(parsed) || gated1688URL(parsed) || !strings.Contains(parsed.Path, "/offer/") {
			return fmt.Errorf("候选 %d title/offer_url 无效", i)
		}
	}
	if len(got.Prov) < len(got.Data)*2 {
		return fmt.Errorf("provenance=%d，不足以覆盖必填字段", len(got.Prov))
	}
	return nil
}
func guard1688Page(page observedPage) *classifiedError {
	if page.Blocked || contains1688(strings.ToLower(page.PrimaryReason), "login", "captcha", "challenge", "登录", "验证") {
		return env1688("页面需要登录或命中挑战", nil)
	}
	if norm1688(page.Status, "page_state_status_") != "ready" {
		return env1688("页面未 ready，禁止输入", nil)
	}
	if page.SnapshotID == "" || page.Epoch == 0 {
		return cap1688("ready PageState 缺少 snapshot_id/epoch", nil)
	}
	return nil
}
func pick1688(page observedPage, match func(string, string) bool) (int64, *classifiedError) {
	refs := []int64{}
	for _, candidate := range page.SafeCandidates {
		role, _ := candidate["role"].(string)
		name, _ := candidate["name"].(string)
		snapshot, _ := candidate["snapshot_id"].(string)
		safety, _ := candidate["safety"].(string)
		ref, refOK := number1688(candidate["ref"])
		epoch, epochOK := number1688(candidate["epoch"])
		if match(role, name) && norm1688(safety, "candidate_safety_") == "safe" && refOK && epochOK &&
			ref > 0 && uint64(epoch) == page.Epoch && snapshot == page.SnapshotID {
			refs = append(refs, ref)
		}
	}
	if len(refs) != 1 {
		return 0, env1688(fmt.Sprintf("安全候选不明确（匹配 %d 个）", len(refs)), nil)
	}
	return refs[0], nil
}
func searchInput1688(role, name string) bool {
	role, name = norm1688(role, "ax_role_"), strings.ToLower(strings.TrimSpace(name))
	return (role == "textbox" || role == "searchbox" || role == "combobox") && contains1688(name, "搜索", "关键词", "找货", "商品", "search")
}
func searchSubmit1688(role, name string) bool {
	role, name = norm1688(role, "ax_role_"), strings.ToLower(strings.TrimSpace(name))
	return (role == "button" || role == "link") && (name == "搜索" || name == "搜货源" || name == "搜全站" || name == "search")
}
func public1688URL(parsed *url.URL) bool {
	if parsed == nil || parsed.User != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return false
	}
	host := strings.ToLower(parsed.Hostname())
	return host == "1688.com" || strings.HasSuffix(host, ".1688.com")
}
func gated1688URL(parsed *url.URL) bool {
	if parsed == nil {
		return false
	}
	value := strings.ToLower(parsed.Hostname() + parsed.EscapedPath() + "?" + parsed.RawQuery)
	return contains1688(value, "login.", "passport.", "/login", "/signin", "/captcha", "/challenge", "/punish")
}
func contains1688(value string, markers ...string) bool {
	for _, marker := range markers {
		if strings.Contains(value, marker) {
			return true
		}
	}
	return false
}
func norm1688(value, prefix string) string {
	return strings.TrimPrefix(strings.ToLower(strings.TrimSpace(value)), prefix)
}
func number1688(value any) (int64, bool) {
	switch number := value.(type) {
	case int64:
		return number, true
	case int:
		return int64(number), true
	case float64:
		return int64(number), number == float64(int64(number))
	default:
		return 0, false
	}
}
func env1688(reason string, err error) *classifiedError {
	return &classifiedError{Class: classEnvironmentSkip, Reason: reason, Err: err}
}
func cap1688(reason string, err error) *classifiedError {
	return &classifiedError{Class: classCapabilityFailure, Reason: reason, Err: err}
}

type probeRT1688 func(*http.Request) (*http.Response, error)

func (fn probeRT1688) RoundTrip(req *http.Request) (*http.Response, error) { return fn(req) }

type caller1688 struct {
	calls []string
	post  json.RawMessage
}

func (c *caller1688) Call(_ context.Context, name string, args map[string]any) (json.RawMessage, *classifiedError) {
	c.calls = append(c.calls, fmt.Sprint(name, ":", args["action"]))
	if name == "observe" {
		return c.post, nil
	}
	return json.RawMessage(`{}`), nil
}
func ready1688(snapshot string, epoch uint64, candidates ...map[string]any) observedPage {
	return observedPage{SnapshotID: snapshot, Epoch: epoch, Status: "ready", SafeCandidates: candidates}
}
func candidate1688(role, name, snapshot string, epoch, ref int64) map[string]any {
	return map[string]any{"role": role, "name": name, "snapshot_id": snapshot, "epoch": epoch, "ref": ref, "safety": "safe"}
}
func Test1688FixtureHermeticFailClosedAndHappyPath(t *testing.T) {
	f := newSite1688Fixture(" 工业轴承 ")
	if err := validatePublicFixture(f); err != nil || !f.Optional() || !f.Interactive() || f.IntentParams()["keyword"] != "工业轴承" {
		t.Fatalf("fixture contract: err=%v fixture=%+v", err, f)
	}
	client := &http.Client{Transport: probeRT1688(func(req *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`<input aria-label="搜索商品">`)), Request: req}, nil
	})}
	if err := f.Preprobe(context.Background(), client); err != nil {
		t.Fatalf("hermetic preprobe: %v", err)
	}
	blockedCaller := &caller1688{}
	blocked := observedPage{Status: "needs_human", Blocked: true, PrimaryReason: "login_required"}
	if got := f.Interact(context.Background(), blockedCaller, "run-1", blocked); got == nil || got.Class != classEnvironmentSkip || len(blockedCaller.calls) != 0 {
		t.Fatalf("登录页必须零输入 skip: got=%v calls=%v", got, blockedCaller.calls)
	}
	caller := &caller1688{post: json.RawMessage(`{"page_state":{"snapshot_id":"s2","epoch":2,"status":"ready"},"safe_candidates":[{"role":"button","name":"搜索","snapshot_id":"s2","epoch":2,"ref":22,"safety":"safe"}]}`)}
	page := ready1688("s1", 1, candidate1688("textbox", "搜索商品", "s1", 1, 11))
	if got := f.Interact(context.Background(), caller, "run-1", page); got != nil || strings.Join(caller.calls, ",") != "act:type,observe:<nil>,act:click" {
		t.Fatalf("type→observe→submit: got=%v calls=%v", got, caller.calls)
	}
}
func Test1688ExtractionSchemaAndAssertion(t *testing.T) {
	f := newSite1688Fixture("")
	args := f.ExtractionArgs("run-1", ready1688("snap", 9))
	if args["result_type"] != "list" || args["snapshot_id"] != "snap" || f.ReplayInputs()["keyword"] != "机械键盘 配件" {
		t.Fatalf("参数化 extraction/replay args=%v", args)
	}
	valid := json.RawMessage(`{"status":"succeeded","token_cost":0,"diagnostics":[],"page_state":{"snapshot_id":"snap","epoch":9,"status":"ready"},"data":[{"title":"工业轴承工厂直供","offer_url":"https://detail.1688.com/offer/123.html"}],"provenance":[{},{}]}`)
	if err := f.AssertExtraction(valid); err != nil {
		t.Fatalf("valid extraction: %v", err)
	}
	invalid := json.RawMessage(`{"status":"succeeded","token_cost":0,"diagnostics":[],"page_state":{"snapshot_id":"snap","epoch":9,"status":"ready"},"data":[],"provenance":[]}`)
	if err := f.AssertExtraction(invalid); err == nil {
		t.Fatal("空 extraction 必须判为能力失败")
	}
}
