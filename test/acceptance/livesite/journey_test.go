package livesite

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

const capabilitySecretSentinel = "PRAXIS-LIVESITE-I5-SENTINEL-DO-NOT-PERSIST"

type failureSignal struct {
	Code    string
	Message string
	Err     error
}

func classifyFailure(signal failureSignal) *classifiedError {
	code := strings.ToUpper(strings.TrimSpace(signal.Code))
	message := strings.ToLower(strings.Join([]string{signal.Code, signal.Message, errorText(signal.Err)}, " "))
	switch {
	case code == "NO_DRIVER" || code == "UNAVAILABLE" ||
		strings.Contains(message, "no browser transport driver") ||
		strings.Contains(message, "未装配驱动") || strings.Contains(message, "driver disabled") ||
		strings.Contains(message, "未装配 profile 库"):
		return &classifiedError{Class: classBlockedByDependency, Reason: "真实浏览器传输未装配: " + failureDetail(signal), Err: signal.Err}
	case code == "NEEDS_HUMAN" || code == "DOM_MISSING" || code == "REQUIRED_FIELD_MISSING" ||
		strings.Contains(message, "captcha") || strings.Contains(message, "challenge") ||
		strings.Contains(message, "人机") || strings.Contains(message, "结构漂移") ||
		strings.Contains(message, "connection refused") || strings.Contains(message, "timeout") ||
		strings.Contains(message, "no such host") || strings.Contains(message, "network is unreachable"):
		return &classifiedError{Class: classEnvironmentSkip, Reason: "站点不可达、结构漂移或人机挑战: " + failureDetail(signal), Err: signal.Err}
	case code == "NON_ZERO_TOKEN" || code == "SECRET_PLAINTEXT" || code == "EMPTY_EXTRACTION":
		return &classifiedError{Class: classCapabilityFailure, Reason: "产品不变量或主链能力断言失败: " + failureDetail(signal), Err: signal.Err}
	default:
		return &classifiedError{Class: classCapabilityFailure, Reason: "未归入环境波动的产品能力失败: " + failureDetail(signal), Err: signal.Err}
	}
}

func failureDetail(signal failureSignal) string {
	detail := strings.TrimSpace(strings.Join([]string{signal.Code, signal.Message, errorText(signal.Err)}, " "))
	if detail == "" {
		return "unspecified"
	}
	return detail
}

func errorText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func TestFailureClassifier(t *testing.T) {
	tests := []struct {
		name string
		in   failureSignal
		want resultClass
	}{
		{"site unreachable", failureSignal{Err: errors.New("dial tcp: network is unreachable")}, classEnvironmentSkip},
		{"schema drift", failureSignal{Code: "DOM_MISSING"}, classEnvironmentSkip},
		{"human challenge", failureSignal{Code: "NEEDS_HUMAN", Message: "captcha challenge"}, classEnvironmentSkip},
		{"empty extraction", failureSignal{Code: "EMPTY_EXTRACTION"}, classCapabilityFailure},
		{"non zero replay", failureSignal{Code: "NON_ZERO_TOKEN"}, classCapabilityFailure},
		{"secret leak", failureSignal{Code: "SECRET_PLAINTEXT"}, classCapabilityFailure},
		{"no driver", failureSignal{Message: "orchestrator: no browser transport driver configured"}, classBlockedByDependency},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := classifyFailure(tt.in); got.Class != tt.want {
				t.Fatalf("class=%s want=%s (%v)", got.Class, tt.want, got)
			}
		})
	}
}

type restToolCaller struct{ harness *daemonHarness }

func (c restToolCaller) Call(ctx context.Context, tool string, args map[string]any) (json.RawMessage, *classifiedError) {
	status, raw, envelope, err := c.harness.callTool(ctx, tool, args)
	if err != nil {
		return nil, classifyFailure(failureSignal{Err: err})
	}
	if status != http.StatusOK {
		return nil, classifyFailure(failureSignal{Message: string(raw), Err: fmt.Errorf("HTTP %d", status)})
	}
	if !envelope.OK {
		var body struct {
			Code    string `json:"code"`
			Message string `json:"message"`
			Reason  string `json:"reason"`
		}
		_ = json.Unmarshal(envelope.Error, &body)
		detail := strings.TrimSpace(body.Message + " " + body.Reason)
		return nil, classifyFailure(failureSignal{
			Code: body.Code, Message: detail,
			Err: fmt.Errorf("tool error: code=%s detail=%s", body.Code, detail),
		})
	}
	return envelope.Result, nil
}

func TestLiveSiteAcceptance(t *testing.T) {
	if os.Getenv(liveSiteGateEnv) != "1" {
		t.Skip("真实站点验收默认跳过；设 PRAXIS_LIVESITE_ACCEPTANCE=1 后运行")
	}

	report := newLiveSiteReport()
	defer report.write(t)

	t.Run("DependencyDowngradeIsStructuredAndNotPass", func(t *testing.T) {
		h := startDaemon(t, prerequisiteStatus{}, false)
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		h.mcpSmoke(t, ctx)
		status, raw, _, err := h.callTool(ctx, "open_session", map[string]any{"domain": "example.com", "tier": "T2"})
		classified := classifyFailure(failureSignal{Message: string(raw), Err: err})
		if status != http.StatusInternalServerError || classified.Class != classBlockedByDependency || !json.Valid(raw) {
			report.add("无驱动降级", classCapabilityFailure, fmt.Sprintf("status=%d class=%s body=%s err=%v", status, classified.Class, raw, err))
			t.Fatalf("无驱动 open_session 未结构化降级: status=%d class=%s body=%s err=%v", status, classified.Class, raw, err)
		}
		report.add("无驱动降级", classBlockedByDependency, "REST 可达且 open_session 返回 JSON 结构化未装配驱动错误；主链未记为通过")
	})

	prereq, blockedReason := livePrerequisites(t)
	if blockedReason != "" {
		report.add("真实 T2/Chrome 前置", classBlockedByDependency, blockedReason)
		t.Skip("blocked-by-dependency: " + blockedReason)
	}
	report.RealChrome = true
	report.ChromeVersion = prereq.ChromeVersion

	baseline := liveSiteProcessSnapshot()
	h := startDaemon(t, prereq, true)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()
	h.mcpSmoke(t, ctx)
	report.add("MCP /mcp smoke", classPass, "streamable HTTP 调用 search_skills 返回统一语义信封")

	fixtures := []siteFixture{doubanFixture{}, booksFixture{}}
	for _, f := range optionalLiveSiteFixtures() {
		fixtures = append(fixtures, f)
	}
	for _, fixture := range fixtures {
		fixture := fixture
		report.Targets = append(report.Targets, fixture.TargetURL())
		t.Run(fixture.ID(), func(t *testing.T) {
			runFixtureJourney(t, ctx, h, fixture, report)
		})
	}
	if !report.hasPass("douban-top250 main chain") && !report.hasPass("books-to-scrape main chain") {
		report.add("纯抽取必过主链", classCapabilityFailure, "豆瓣与 Books to Scrape 均未完成抽取→结晶→0 Token 回放→Web 取证")
		t.Error("纯抽取必过主链未完成：豆瓣或 Books to Scrape 至少一条必须真实通过")
	}

	if sentinel := os.Getenv("PRAXIS_LIVESITE_SECRET_SENTINEL"); sentinel != "" {
		if err := scanHarnessForSentinel(h, sentinel); err != nil {
			report.add("I-5 sentinel scanner", classCapabilityFailure, err.Error())
			t.Errorf("%v", err)
		} else {
			report.add("I-5 sentinel scanner", classPass, "工具响应、Web API、daemon 输出与隔离数据目录均无 sentinel 明文")
		}
	} else {
		report.add("I-5 sentinel scanner", classEnvironmentSkip, "未设置 PRAXIS_LIVESITE_SECRET_SENTINEL；scanner 单元测试已执行，运行时注入检查未覆盖")
	}
	h.assertNoSecretPlaintext(t)
	h.stop(t)
	if err := waitForNoNewLiveSiteProcesses(baseline, 12*time.Second); err != nil {
		report.add("资源清理", classCapabilityFailure, err.Error())
		t.Errorf("%v", err)
	} else {
		report.add("资源清理", classPass, "daemon 已优雅停止，未发现新增 driver-cdp/验收 Chrome 孤儿进程")
	}
}

func livePrerequisites(t *testing.T) (prerequisiteStatus, string) {
	t.Helper()
	root := repoRoot(t)
	status := prerequisiteStatus{
		VenvPython: envOrDefault("PRAXIS_LIVESITE_VENV", filepath.Join(root, "drivers", "driver-cdp", ".venv", "bin", "python")),
		ChromePath: envOrDefault("PRAXIS_LIVESITE_CHROME", defaultChrome),
	}
	archives, _ := filepath.Glob(filepath.Join(root, "openspec", "changes", "archive", "*-browser-transport-runtime-wiring"))
	status.DriverArchive = len(archives) > 0
	if !status.DriverArchive {
		return status, "browser-transport-runtime-wiring 尚未归档"
	}
	for _, item := range []struct{ path, name string }{{status.VenvPython, "driver-cdp venv python"}, {status.ChromePath, "真实 Chrome"}} {
		info, err := os.Stat(item.path)
		if err != nil || info.IsDir() || info.Mode()&0o111 == 0 {
			return status, fmt.Sprintf("缺少可执行的 %s（%s）", item.name, item.path)
		}
	}
	status.ChromeVersion = executableVersion(status.ChromePath)
	return status, ""
}

type intentParamsFixture interface{ IntentParams() map[string]string }

type replayInputsFixture interface{ ReplayInputs() map[string]any }

// optionalLiveSiteFixtures 由可选 fixture 通过 registerOptionalLiveSiteFixture 注册；
// 这样 1688 的站点波动不会成为豆瓣必过主链的编译或运行前置。
var registeredOptionalFixtures []siteFixture

func registerOptionalLiveSiteFixture(f siteFixture) {
	registeredOptionalFixtures = append(registeredOptionalFixtures, f)
}

func optionalLiveSiteFixtures() []siteFixture {
	return append([]siteFixture(nil), registeredOptionalFixtures...)
}

func runFixtureJourney(t *testing.T, ctx context.Context, h *daemonHarness, fixture siteFixture, report *liveSiteReport) {
	t.Helper()
	if err := validatePublicFixture(fixture); err != nil {
		report.add(fixture.ID()+" fixture contract", classCapabilityFailure, err.Error())
		t.Fatal(err)
	}
	if classified := fixture.Preprobe(ctx, acceptanceHTTPClient(20*time.Second)); classified != nil {
		report.add(fixture.ID()+" preprobe", classified.Class, classified.Error())
		if classified.Class == classEnvironmentSkip || classified.Class == classBlockedByDependency {
			t.Skip(classified.Error())
		}
		t.Fatal(classified)
	}
	report.add(fixture.ID()+" preprobe", classPass, "公开免登录目标可达且预探测结构存在")

	caller := restToolCaller{harness: h}
	openArgs := map[string]any{
		"domain": fixture.Domain(), "intent": "live site acceptance " + fixture.ID(), "tier": "T2",
	}
	if source, ok := fixture.(intentParamsFixture); ok {
		openArgs["intent_params"] = source.IntentParams()
	}
	open := requireFixtureCall(t, caller, ctx, "open_session", openArgs, fixture, report)
	var opened struct {
		Session   string `json:"session"`
		Execution struct {
			Tier          string `json:"tier"`
			Driver        string `json:"driver"`
			ChromeVersion string `json:"chrome_version"`
			Transport     string `json:"transport"`
		} `json:"execution"`
	}
	decodeRaw(t, open, &opened, "open_session")
	if opened.Session == "" || !strings.EqualFold(opened.Execution.Tier, "T2") || opened.Execution.Driver == "" || opened.Execution.ChromeVersion == "" {
		report.add(fixture.ID()+" real execution", classCapabilityFailure, fmt.Sprintf("缺真实执行元数据: %+v", opened))
		t.Fatalf("open_session 未证明 T2 真实 Chrome: %+v", opened)
	}
	closed := false
	defer func() {
		if closed {
			return
		}
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_, _ = caller.Call(cleanupCtx, "close_session", map[string]any{"session": opened.Session})
	}()

	requireFixtureCall(t, caller, ctx, "act", map[string]any{
		"session": opened.Session, "action": "navigate", "url": fixture.TargetURL(), "intent": "打开公开验收页",
	}, fixture, report)
	observed := observeFixture(t, caller, ctx, opened.Session, fixture, report)
	if classified := fixture.Interact(ctx, caller, opened.Session, observed); classified != nil {
		report.add(fixture.ID()+" interaction", classified.Class, classified.Error())
		if classified.Class == classEnvironmentSkip || classified.Class == classBlockedByDependency {
			t.Skip(classified.Error())
		}
		t.Fatal(classified)
	}
	if fixture.Interactive() {
		observed = observeFixture(t, caller, ctx, opened.Session, fixture, report)
	}

	extracted := requireFixtureCall(t, caller, ctx, "extract", fixture.ExtractionArgs(opened.Session, observed), fixture, report)
	if err := fixture.AssertExtraction(extracted); err != nil {
		classified := classifyFailure(failureSignal{Code: "EMPTY_EXTRACTION", Err: err})
		report.add(fixture.ID()+" extraction", classified.Class, classified.Error())
		t.Fatal(classified)
	}
	report.add(fixture.ID()+" extraction", classPass, "REST extract 返回非空且符合 fixture schema")

	closedRaw := requireFixtureCall(t, caller, ctx, "close_session", map[string]any{
		"session": opened.Session, "save_as": "live-site-" + fixture.ID() + "@" + fixture.Domain(),
	}, fixture, report)
	closed = true
	var crystallized struct {
		Crystallized bool   `json:"crystallized"`
		SkillRef     string `json:"skill_ref"`
		Version      string `json:"version"`
		Status       string `json:"status"`
	}
	decodeRaw(t, closedRaw, &crystallized, "close_session")
	if !crystallized.Crystallized || crystallized.SkillRef == "" || crystallized.Version == "" || crystallized.Status != "draft" {
		report.add(fixture.ID()+" crystallization", classCapabilityFailure, fmt.Sprintf("返回=%+v", crystallized))
		t.Fatalf("close_session 未结晶为显式 draft: %+v", crystallized)
	}

	getRaw := requireFixtureCall(t, caller, ctx, "get_skill", map[string]any{
		"skill_ref": crystallized.SkillRef, "version": crystallized.Version,
	}, fixture, report)
	var got struct {
		SkillRef string `json:"skill_ref"`
		Version  string `json:"version"`
		Status   string `json:"status"`
	}
	decodeRaw(t, getRaw, &got, "get_skill")
	if got.SkillRef != crystallized.SkillRef || got.Version != crystallized.Version || got.Status != "draft" {
		report.add(fixture.ID()+" get_skill draft", classCapabilityFailure, fmt.Sprintf("返回=%+v", got))
		t.Fatalf("get_skill 显式版本未读回 draft: %+v", got)
	}
	report.add(fixture.ID()+" crystallization/get_skill", classPass, crystallized.SkillRef+"@"+crystallized.Version+" draft 可显式读取")

	replayArgs := map[string]any{"skill_ref": crystallized.SkillRef + "@" + crystallized.Version, "tier": "T2"}
	if source, ok := fixture.(replayInputsFixture); ok {
		replayArgs["inputs"] = source.ReplayInputs()
	} else if source, ok := fixture.(intentParamsFixture); ok {
		replayArgs["inputs"] = source.IntentParams()
	}
	replayed := requireFixtureCall(t, caller, ctx, "run_skill", replayArgs, fixture, report)
	var replay struct {
		RunID      string             `json:"run_id"`
		Status     string             `json:"status"`
		Cost       map[string]float64 `json:"cost"`
		HealEvents []json.RawMessage  `json:"heal_events"`
	}
	decodeRaw(t, replayed, &replay, "run_skill")
	if replay.RunID == "" || replay.Status != "succeeded" || replay.Cost["tokens"] != 0 || len(replay.HealEvents) != 0 {
		classified := classifyFailure(failureSignal{Code: "NON_ZERO_TOKEN", Message: fmt.Sprintf("replay=%+v", replay)})
		report.add(fixture.ID()+" run_skill@version", classified.Class, classified.Error())
		t.Fatal(classified)
	}
	detail := replay.RunID + " succeeded，cost.tokens=0，heal_events=[]"
	if _, ok := fixture.(replayInputsFixture); ok {
		detail += "，已使用不同于探索值的 inputs 换参回放"
	}
	report.add(fixture.ID()+" run_skill@version", classPass, detail)
	assertWebEvidence(t, ctx, h, fixture, replay.RunID, report)
	report.add(fixture.ID()+" main chain", classPass, "真实 T2 Chrome 完成抽取、结晶、显式 draft 0 Token 回放与 Web API 取证")
}

func requireFixtureCall(t *testing.T, caller restToolCaller, ctx context.Context, tool string, args map[string]any, fixture siteFixture, report *liveSiteReport) json.RawMessage {
	t.Helper()
	raw, classified := caller.Call(ctx, tool, args)
	if classified == nil {
		return raw
	}
	report.add(fixture.ID()+" REST "+tool, classified.Class, classified.Error())
	if classified.Class == classEnvironmentSkip || classified.Class == classBlockedByDependency {
		t.Skip(classified.Error())
	}
	t.Fatal(classified)
	return nil
}

func observeFixture(t *testing.T, caller restToolCaller, ctx context.Context, session string, fixture siteFixture, report *liveSiteReport) observedPage {
	t.Helper()
	raw := requireFixtureCall(t, caller, ctx, "observe", map[string]any{
		"session": session, "modalities": []string{"ax", "screenshot", "dom"},
	}, fixture, report)
	var wire struct {
		PageState      observedPage     `json:"page_state"`
		SafeCandidates []map[string]any `json:"safe_candidates"`
	}
	decodeRaw(t, raw, &wire, "observe")
	observed := wire.PageState
	observed.SafeCandidates = wire.SafeCandidates
	if observed.Status != "ready" || observed.Blocked || observed.SnapshotID == "" || observed.Epoch == 0 {
		classified := classifyFailure(failureSignal{Code: "NEEDS_HUMAN", Message: observed.PrimaryReason})
		report.add(fixture.ID()+" observe", classified.Class, classified.Error())
		t.Skip(classified.Error())
	}
	return observed
}

func decodeRaw(t *testing.T, raw json.RawMessage, out any, label string) {
	t.Helper()
	if err := json.Unmarshal(raw, out); err != nil {
		t.Fatalf("%s 解码失败: %v payload=%s", label, err, raw)
	}
}

func assertWebEvidence(t *testing.T, ctx context.Context, h *daemonHarness, fixture siteFixture, runID string, report *liveSiteReport) {
	t.Helper()
	detail := getWebData(t, ctx, h, "/api/v1/runs/"+runID)
	var runDetail struct {
		Run struct {
			RunID        string `json:"run_id"`
			RunTokenCost int64  `json:"run_token_cost"`
		} `json:"run"`
		HealEvents []json.RawMessage `json:"heal_events"`
		Artifacts  []struct {
			DownloadURL string `json:"download_url"`
			PreviewURL  string `json:"preview_url"`
		} `json:"artifacts"`
	}
	decodeRaw(t, detail, &runDetail, "Web API run detail")
	if runDetail.Run.RunID != runID || runDetail.Run.RunTokenCost != 0 || len(runDetail.HealEvents) != 0 {
		classified := classifyFailure(failureSignal{Code: "NON_ZERO_TOKEN", Message: string(detail)})
		report.add(fixture.ID()+" Web API run ledger", classified.Class, classified.Error())
		t.Fatal(classified)
	}
	report.add(fixture.ID()+" Web API run ledger", classPass, "/runs/:id 复核 run_token_cost=0，heal_events=[]")

	trace := getWebData(t, ctx, h, "/api/v1/runs/"+runID+"/trace")
	network := getWebData(t, ctx, h, "/api/v1/runs/"+runID+"/network")
	for label, raw := range map[string]json.RawMessage{"trace": trace, "network": network} {
		var available struct {
			Status string            `json:"status"`
			Items  []json.RawMessage `json:"items"`
		}
		decodeRaw(t, raw, &available, label)
		if available.Status != "available" || len(available.Items) == 0 {
			report.add(fixture.ID()+" Web API "+label, classCapabilityFailure, fmt.Sprintf("status=%s items=%d", available.Status, len(available.Items)))
			t.Fatalf("%s 取证不可用或为空: %s", label, raw)
		}
		report.add(fixture.ID()+" Web API "+label, classPass, fmt.Sprintf("status=available，items=%d", len(available.Items)))
	}

	urls := artifactURLs(detail, trace)
	if len(urls) == 0 {
		report.add(fixture.ID()+" Web API artifact", classEnvironmentSkip, "本次 Run 未声明可下载 step artifact；未伪造 artifact 通过结论")
		return
	}
	status, raw, err := h.getWeb(ctx, urls[0])
	if err != nil || status != http.StatusOK || len(raw) == 0 {
		report.add(fixture.ID()+" Web API artifact", classCapabilityFailure, fmt.Sprintf("GET %s status=%d bytes=%d err=%v", urls[0], status, len(raw), err))
		t.Fatalf("artifact 取证失败: GET %s status=%d bytes=%d err=%v", urls[0], status, len(raw), err)
	}
	report.add(fixture.ID()+" Web API artifact", classPass, fmt.Sprintf("GET %s 返回 %d bytes", urls[0], len(raw)))
}

func getWebData(t *testing.T, ctx context.Context, h *daemonHarness, path string) json.RawMessage {
	t.Helper()
	status, raw, err := h.getWeb(ctx, path)
	if err != nil || status != http.StatusOK {
		t.Fatalf("Web API GET %s: status=%d err=%v body=%s", path, status, err, raw)
	}
	var envelope struct {
		Data  json.RawMessage `json:"data"`
		Error json.RawMessage `json:"error"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil || len(envelope.Data) == 0 || string(envelope.Data) == "null" || string(envelope.Error) != "null" {
		t.Fatalf("Web API GET %s 信封无效: err=%v body=%s", path, err, raw)
	}
	return envelope.Data
}

func artifactURLs(blobs ...json.RawMessage) []string {
	seen := map[string]bool{}
	var out []string
	var walk func(any)
	walk = func(value any) {
		switch typed := value.(type) {
		case map[string]any:
			for key, child := range typed {
				if (key == "download_url" || key == "preview_url") && strings.HasPrefix(fmt.Sprint(child), "/api/v1/runs/") {
					url := fmt.Sprint(child)
					if !seen[url] {
						seen[url], out = true, append(out, url)
					}
				}
				walk(child)
			}
		case []any:
			for _, child := range typed {
				walk(child)
			}
		}
	}
	for _, blob := range blobs {
		var value any
		if json.Unmarshal(blob, &value) == nil {
			walk(value)
		}
	}
	return out
}

func scanHarnessForSentinel(h *daemonHarness, sentinel string) error {
	if sentinel == "" {
		return nil
	}
	if strings.Contains(h.output.String(), sentinel) {
		return fmt.Errorf("I-5 违规：daemon 输出含 sentinel 明文")
	}
	h.responsesMu.Lock()
	responses := append([][]byte(nil), h.responses...)
	h.responsesMu.Unlock()
	for i, raw := range responses {
		if bytes.Contains(raw, []byte(sentinel)) {
			return fmt.Errorf("I-5 违规：工具/Web API 响应 %d 含 sentinel 明文", i)
		}
	}
	return filepath.WalkDir(h.dataRoot, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		raw, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		if bytes.Contains(raw, []byte(sentinel)) {
			return fmt.Errorf("I-5 违规：隔离数据文件 %s 含 sentinel 明文", filepath.Base(path))
		}
		return nil
	})
}

func TestSentinelScannerDetectsPlaintext(t *testing.T) {
	h := &daemonHarness{dataRoot: t.TempDir(), output: &synchronizedBuffer{}}
	h.recordResponse([]byte("safe"))
	if err := scanHarnessForSentinel(h, capabilitySecretSentinel); err != nil {
		t.Fatalf("安全输入误报: %v", err)
	}
	h.recordResponse([]byte("prefix " + capabilitySecretSentinel + " suffix"))
	if err := scanHarnessForSentinel(h, capabilitySecretSentinel); err == nil {
		t.Fatal("sentinel 明文未被 scanner 检出")
	}
}

func liveSiteProcessSnapshot() map[int]string {
	out, err := exec.Command("ps", "-eo", "pid=,args=").Output()
	if err != nil {
		return map[int]string{}
	}
	result := map[int]string{}
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		lower := strings.ToLower(strings.Join(fields[1:], " "))
		if !strings.Contains(lower, "driver_cdp") && !(strings.Contains(lower, "chrome") && strings.Contains(lower, "praxis-cdp-")) {
			continue
		}
		pid, err := strconv.Atoi(fields[0])
		if err == nil {
			result[pid] = strings.Join(fields[1:], " ")
		}
	}
	return result
}

func waitForNoNewLiveSiteProcesses(before map[int]string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		after := liveSiteProcessSnapshot()
		var leaked []string
		for pid, command := range after {
			if _, existed := before[pid]; !existed {
				leaked = append(leaked, fmt.Sprintf("pid=%d %s", pid, command))
			}
		}
		if len(leaked) == 0 {
			return nil
		}
		if time.Now().After(deadline) {
			sort.Strings(leaked)
			return fmt.Errorf("检测到新增孤儿 driver/Chrome 进程: %s", strings.Join(leaked, "; "))
		}
		time.Sleep(200 * time.Millisecond)
	}
}
