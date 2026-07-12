// search_test.go 守护技能检索与查看三工具（任务 3.1，spec「技能检索与查看
// 工具」四场景）：经 NewToolset + Dispatch 走完整注册表链路；SkillCatalog 用
// 内存 fake 并记录方法调用——证明检索全程只触达 ListSkills/GetVersion 读面、
// 零 LLM/cognition 调用（Deps 不注入 Router，任何认知调用必然 panic/失败）。
package agenttools_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/internal/agenttools"
	"github.com/WW-AI-Lab/Agent-RPA/internal/registry"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// fakeCatalog 是 SkillCatalog 的内存实现；calls 记录方法名供"只读面触达"断言。
type fakeCatalog struct {
	listings []*registry.SkillListing
	// versions: skillRef -> version -> 版本记录。
	versions map[string]map[string]*registry.SkillVersion
	// diffs: "ref|from|to" -> diff。
	diffs map[string]*skillpkg.Diff
	calls []string
}

func (f *fakeCatalog) ListSkills(_ context.Context, filter registry.SkillListFilter) ([]*registry.SkillListing, error) {
	f.calls = append(f.calls, "ListSkills")
	out := make([]*registry.SkillListing, 0, len(f.listings))
	for _, l := range f.listings {
		if filter.Site != "" && l.Site != filter.Site {
			continue
		}
		if filter.PublishedOnly && l.PublishedVersion == "" {
			continue
		}
		out = append(out, l)
	}
	return out, nil
}

func (f *fakeCatalog) GetSkill(_ context.Context, skillRef string) (*registry.Skill, error) {
	f.calls = append(f.calls, "GetSkill")
	for _, l := range f.listings {
		if l.SkillRef == skillRef {
			s := l.Skill
			return &s, nil
		}
	}
	return nil, registry.ErrSkillNotFound
}

func (f *fakeCatalog) GetVersion(_ context.Context, skillRef, version string) (*registry.SkillVersion, error) {
	f.calls = append(f.calls, "GetVersion")
	vs, ok := f.versions[skillRef]
	if !ok {
		return nil, registry.ErrSkillNotFound
	}
	v, ok := vs[version]
	if !ok {
		return nil, registry.ErrVersionNotFound
	}
	return v, nil
}

func (f *fakeCatalog) ListVersions(_ context.Context, skillRef string) ([]*registry.SkillVersion, error) {
	f.calls = append(f.calls, "ListVersions")
	vs, ok := f.versions[skillRef]
	if !ok {
		return nil, registry.ErrSkillNotFound
	}
	out := make([]*registry.SkillVersion, 0, len(vs))
	for _, v := range vs {
		out = append(out, v)
	}
	return out, nil
}

func (f *fakeCatalog) GetDiff(_ context.Context, skillRef, from, to string) (*skillpkg.Diff, error) {
	f.calls = append(f.calls, "GetDiff")
	d, ok := f.diffs[skillRef+"|"+from+"|"+to]
	if !ok {
		return nil, registry.ErrVersionNotFound
	}
	return d, nil
}

// skillDoc 构造一份含动作图内部细节（target_locators）与 %vault:...% 占位
// 的技能包 JSON——供"检索不暴露内部细节 / 出口只见占位"断言用。
func skillDoc(t *testing.T, ref, version, site, name, desc, when string, trust float64, status skillpkg.Status) []byte {
	t.Helper()
	pkg := skillpkg.SkillPackage{
		Manifest: skillpkg.Manifest{
			SkillRef: ref, Version: version, Site: site,
			Name: name, Description: desc, WhenToUse: when,
			Status: status, TrustScore: &trust,
		},
		IO: skillpkg.IO{
			Inputs:       map[string]skillpkg.InputSpec{"query": {Type: "string", Required: true, Desc: "检索词"}},
			Secrets:      []string{"%vault:" + site + ".login.password%"},
			OutputSchema: map[string]any{"items": "array"},
		},
		ActionGraph: skillpkg.ActionGraph{
			Entry: "n1",
			Nodes: map[string]skillpkg.Node{
				"n1": {
					Type: skillpkg.NodeClick, Intent: "内部动作", Next: "done",
					TargetLocators: []skillpkg.Locator{{Kind: skillpkg.LocatorCSS, Value: "#internal-only-selector", Rank: 0.9}},
					Assertions:     []skillpkg.Assertion{{Kind: skillpkg.AssertElementVisible, Expr: "role=main"}},
				},
			},
		},
		Provenance: skillpkg.Provenance{ExploredBy: skillpkg.ExploredBy{Model: "test", At: "2026-07-12T00:00:00Z"}},
	}
	b, err := json.Marshal(pkg)
	if err != nil {
		t.Fatalf("marshal skill doc: %v", err)
	}
	return b
}

func addSkill(f *fakeCatalog, ref, site string, trust float64, publishedVersion string, versions map[string]*registry.SkillVersion) {
	f.listings = append(f.listings, &registry.SkillListing{
		Skill:            registry.Skill{SkillRef: ref, Site: site, TrustScore: trust},
		PublishedVersion: publishedVersion,
	})
	if f.versions == nil {
		f.versions = map[string]map[string]*registry.SkillVersion{}
	}
	f.versions[ref] = versions
}

// searchFixture 构造检索场景注册表：三个可命中技能（分数/信任分梯度）+
// 一个不命中技能。query "比价 ECOM-X"（大小写不敏感）下的确定性分数：
//   - compare-deep@ecom-x   分 5（比价×3 + ecom-x×2），trust 0.8
//   - order-submit@ecom-x   分 2（ecom-x×2），trust 0.9
//   - report-gen@site-r     分 2（比价×2），trust 0.5
//   - zz-noise@other        分 0 → 不返回
func searchFixture(t *testing.T) *fakeCatalog {
	t.Helper()
	f := &fakeCatalog{}
	mk := func(ref, site, name, desc, when string, trust float64) map[string]*registry.SkillVersion {
		return map[string]*registry.SkillVersion{
			"1.0.0": {
				SkillRef: ref, Version: "1.0.0", Status: skillpkg.StatusPublished,
				Document: skillDoc(t, ref, "1.0.0", site, name, desc, when, trust, skillpkg.StatusPublished),
			},
		}
	}
	addSkill(f, "compare-deep@ecom-x", "ecom-x.example", 0.8, "1.0.0",
		mk("compare-deep@ecom-x", "ecom-x.example", "深度比价", "登录 ecom-x 后搜索并比价", "需要比价时", 0.8))
	addSkill(f, "order-submit@ecom-x", "ecom-x.example", 0.9, "1.0.0",
		mk("order-submit@ecom-x", "ecom-x.example", "提交订单", "在 ecom-x 下单", "需要下单时", 0.9))
	addSkill(f, "report-gen@site-r", "report.example", 0.5, "1.0.0",
		mk("report-gen@site-r", "report.example", "报表生成", "汇总比价结果生成报表", "需要比价汇总报表时", 0.5))
	addSkill(f, "zz-noise@other", "other.example", 0.9, "1.0.0",
		mk("zz-noise@other", "other.example", "噪声", "无关内容", "从不", 0.9))
	return f
}

func dispatch(t *testing.T, cat agenttools.SkillCatalog, tool string, args map[string]any) (any, error) {
	t.Helper()
	// 除 Skills 外全部接缝为空：任何 LLM/cognition 触达都不可能发生。
	reg, err := agenttools.NewToolset(agenttools.Deps{Skills: cat})
	if err != nil {
		t.Fatalf("NewToolset: %v", err)
	}
	return reg.Dispatch(context.Background(), &agenttools.Call{Tool: tool, Args: args})
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	return string(b)
}

// 场景 1：命中集合与排序（匹配度优先、trust 次之），每条含 io_schema，
// 且全程只触达 ListSkills/GetVersion 只读面（零 LLM）。
func TestSearchSkillsRankingDeterministic(t *testing.T) {
	f := searchFixture(t)
	payload, err := dispatch(t, f, "search_skills", map[string]any{"query": "比价 ECOM-X"})
	if err != nil {
		t.Fatalf("search_skills: %v", err)
	}
	var got struct {
		Skills []struct {
			SkillRef string         `json:"skill_ref"`
			Desc     string         `json:"desc"`
			Trust    float64        `json:"trust"`
			IOSchema map[string]any `json:"io_schema"`
		} `json:"skills"`
	}
	if err := json.Unmarshal([]byte(mustJSON(t, payload)), &got); err != nil {
		t.Fatalf("decode result: %v", err)
	}

	wantOrder := []string{"compare-deep@ecom-x", "order-submit@ecom-x", "report-gen@site-r"}
	if len(got.Skills) != len(wantOrder) {
		t.Fatalf("命中数 = %d, want %d; got %s", len(got.Skills), len(wantOrder), mustJSON(t, payload))
	}
	for i, want := range wantOrder {
		if got.Skills[i].SkillRef != want {
			t.Errorf("排序[%d] = %s, want %s（匹配分降序 → trust 降序）", i, got.Skills[i].SkillRef, want)
		}
	}
	for _, s := range got.Skills {
		if s.Desc == "" {
			t.Errorf("%s 缺 desc", s.SkillRef)
		}
		if _, ok := s.IOSchema["inputs"]; !ok {
			t.Errorf("%s 的 io_schema 缺 inputs: %v", s.SkillRef, s.IOSchema)
		}
		if _, ok := s.IOSchema["output_schema"]; !ok {
			t.Errorf("%s 的 io_schema 缺 output_schema: %v", s.SkillRef, s.IOSchema)
		}
	}
	if got.Skills[0].Trust != 0.8 || got.Skills[1].Trust != 0.9 {
		t.Errorf("trust 透传错误: %v", got.Skills)
	}
	for _, c := range f.calls {
		if c != "ListSkills" && c != "GetVersion" {
			t.Errorf("检索触达了只读枚举面之外的方法: %s（全部调用 %v）", c, f.calls)
		}
	}
}

// 场景 2：无命中 query（含站点过滤不命中）返回空列表而非错误、而非 null。
func TestSearchSkillsEmptyResultIsListNotError(t *testing.T) {
	f := searchFixture(t)
	for name, args := range map[string]map[string]any{
		"query 无命中": {"query": "量子退火 完全无关"},
		"site 无命中":  {"query": "比价", "site": "no-such-site.example"},
	} {
		t.Run(name, func(t *testing.T) {
			payload, err := dispatch(t, f, "search_skills", args)
			if err != nil {
				t.Fatalf("空集必须是正常返回而非错误: %v", err)
			}
			raw := mustJSON(t, payload)
			if !strings.Contains(raw, `"skills":[]`) {
				t.Errorf("空集必须序列化为空列表（非 null）: %s", raw)
			}
		})
	}
}

// 场景 3：检索返回不暴露动作图/定位器/溯源内部细节（蓝图 06 §3）。
func TestSearchSkillsHidesActionGraphInternals(t *testing.T) {
	f := searchFixture(t)
	payload, err := dispatch(t, f, "search_skills", map[string]any{"query": "比价"})
	if err != nil {
		t.Fatalf("search_skills: %v", err)
	}
	raw := mustJSON(t, payload)
	for _, forbidden := range []string{`"action_graph"`, `"target_locators"`, `"provenance"`, "#internal-only-selector"} {
		if strings.Contains(raw, forbidden) {
			t.Errorf("检索返回泄露内部细节 %s: %s", forbidden, raw)
		}
	}
}

// 场景 4：出口脱敏——%vault:...% 占位原样保留，不出现文档中不存在的明文；
// 用真实 fixture（full-featured.json，含 vault 占位）走 get_skill 全链路。
func TestSkillViewOutputsVaultPlaceholderOnly(t *testing.T) {
	doc, err := os.ReadFile(filepath.Join("..", "..", "pkg", "skillpkg", "testdata", "valid", "full-featured.json"))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	const plaintextCanary = "hunter2-plaintext-password"
	if strings.Contains(string(doc), plaintextCanary) {
		t.Fatalf("fixture 不应含明文哨兵串")
	}
	f := &fakeCatalog{}
	addSkill(f, "login-search-compare@ecom-x", "ecom-x.example", 0.9, "1.1.1",
		map[string]*registry.SkillVersion{
			"1.1.1": {SkillRef: "login-search-compare@ecom-x", Version: "1.1.1", Status: skillpkg.StatusPublished, Document: doc},
		})

	// search_skills 出口：secrets 占位透传、无明文。
	searchPayload, err := dispatch(t, f, "search_skills", map[string]any{"query": "比价"})
	if err != nil {
		t.Fatalf("search_skills: %v", err)
	}
	searchRaw := mustJSON(t, searchPayload)
	if !strings.Contains(searchRaw, "%vault:ecom-x.login.password%") {
		t.Errorf("io_schema.secrets 的 vault 占位必须原样保留: %s", searchRaw)
	}
	if strings.Contains(searchRaw, plaintextCanary) {
		t.Errorf("检索出口出现明文哨兵串")
	}

	// get_skill 出口：完整文档中占位原样保留、无明文注入。
	getPayload, err := dispatch(t, f, "get_skill", map[string]any{"skill_ref": "login-search-compare@ecom-x"})
	if err != nil {
		t.Fatalf("get_skill: %v", err)
	}
	getRaw := mustJSON(t, getPayload)
	if !strings.Contains(getRaw, "%vault:ecom-x.login.password%") {
		t.Errorf("get_skill 文档的 vault 占位必须原样保留: %s", getRaw)
	}
	if strings.Contains(getRaw, plaintextCanary) {
		t.Errorf("get_skill 出口出现明文哨兵串")
	}
}

// get_skill 版本解析：缺省取 published 中 semver 最大；无 published 时取
// 全体最大并如实返回 status；显式 version 精确命中。
func TestGetSkillVersionResolution(t *testing.T) {
	f := &fakeCatalog{}
	mkVer := func(ref, version string, status skillpkg.Status) *registry.SkillVersion {
		return &registry.SkillVersion{
			SkillRef: ref, Version: version, Status: status,
			Document: skillDoc(t, ref, version, "site.example", "名字", "描述", "何时", 0.5, status),
		}
	}
	addSkill(f, "ver-skill@site", "site.example", 0.5, "1.1.0", map[string]*registry.SkillVersion{
		"1.0.0": mkVer("ver-skill@site", "1.0.0", skillpkg.StatusPublished),
		"1.1.0": mkVer("ver-skill@site", "1.1.0", skillpkg.StatusPublished),
		"1.2.0": mkVer("ver-skill@site", "1.2.0", skillpkg.StatusTrialing),
	})
	addSkill(f, "draft-skill@site", "site.example", 0.1, "", map[string]*registry.SkillVersion{
		"0.1.0": mkVer("draft-skill@site", "0.1.0", skillpkg.StatusDraft),
		"0.2.0": mkVer("draft-skill@site", "0.2.0", skillpkg.StatusDraft),
	})

	decode := func(payload any) (skillRef, version, status string, document map[string]any) {
		var got struct {
			SkillRef string         `json:"skill_ref"`
			Version  string         `json:"version"`
			Status   string         `json:"status"`
			Document map[string]any `json:"document"`
		}
		if err := json.Unmarshal([]byte(mustJSON(t, payload)), &got); err != nil {
			t.Fatalf("decode: %v", err)
		}
		return got.SkillRef, got.Version, got.Status, got.Document
	}

	t.Run("缺省解析 published 最大版本", func(t *testing.T) {
		payload, err := dispatch(t, f, "get_skill", map[string]any{"skill_ref": "ver-skill@site"})
		if err != nil {
			t.Fatalf("get_skill: %v", err)
		}
		ref, version, status, document := decode(payload)
		if ref != "ver-skill@site" || version != "1.1.0" || status != "published" {
			t.Errorf("got (%s, %s, %s), want (ver-skill@site, 1.1.0, published)", ref, version, status)
		}
		if _, ok := document["manifest"]; !ok {
			t.Errorf("document 必须是完整解析文档，缺 manifest: %v", document)
		}
	})

	t.Run("显式 version 精确命中", func(t *testing.T) {
		payload, err := dispatch(t, f, "get_skill", map[string]any{"skill_ref": "ver-skill@site", "version": "1.2.0"})
		if err != nil {
			t.Fatalf("get_skill: %v", err)
		}
		_, version, status, _ := decode(payload)
		if version != "1.2.0" || status != "trialing" {
			t.Errorf("got (%s, %s), want (1.2.0, trialing)", version, status)
		}
	})

	t.Run("无 published 时取最大版本并如实返回 status", func(t *testing.T) {
		payload, err := dispatch(t, f, "get_skill", map[string]any{"skill_ref": "draft-skill@site"})
		if err != nil {
			t.Fatalf("get_skill: %v", err)
		}
		_, version, status, _ := decode(payload)
		if version != "0.2.0" || status != "draft" {
			t.Errorf("got (%s, %s), want (0.2.0, draft)", version, status)
		}
	})

	t.Run("技能不存在返回 SKILL_NOT_FOUND 信封", func(t *testing.T) {
		_, err := dispatch(t, f, "get_skill", map[string]any{"skill_ref": "no-such@site"})
		var toolErr *agenttools.ToolError
		if !errors.As(err, &toolErr) || toolErr.Code != agenttools.CodeSkillNotFound {
			t.Fatalf("want SKILL_NOT_FOUND 信封, got %v", err)
		}
	})
}

// diff_skill 正常路径：透传 registry 持久化 diff，形状 {skill_ref, from, to, diff}。
func TestDiffSkillHappyPath(t *testing.T) {
	f := searchFixture(t)
	f.diffs = map[string]*skillpkg.Diff{
		"compare-deep@ecom-x|1.0.0|1.0.1": {
			Added:    []string{"n13"},
			Modified: []skillpkg.NodeModification{{NodeID: "n5", ArgsChanged: true}},
		},
	}
	payload, err := dispatch(t, f, "diff_skill", map[string]any{
		"skill_ref": "compare-deep@ecom-x", "from": "1.0.0", "to": "1.0.1",
	})
	if err != nil {
		t.Fatalf("diff_skill: %v", err)
	}
	var got struct {
		SkillRef string        `json:"skill_ref"`
		From     string        `json:"from"`
		To       string        `json:"to"`
		Diff     skillpkg.Diff `json:"diff"`
	}
	if err := json.Unmarshal([]byte(mustJSON(t, payload)), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.SkillRef != "compare-deep@ecom-x" || got.From != "1.0.0" || got.To != "1.0.1" {
		t.Errorf("引用回显错误: %+v", got)
	}
	if len(got.Diff.Added) != 1 || got.Diff.Added[0] != "n13" ||
		len(got.Diff.Modified) != 1 || got.Diff.Modified[0].NodeID != "n5" {
		t.Errorf("diff 透传错误: %s", mustJSON(t, payload))
	}
}
