package invariants

import (
	"context"
	"encoding/json"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/drivers/fake"
	"github.com/WW-AI-Lab/Agent-RPA/internal/fingerprint"
	"github.com/WW-AI-Lab/Agent-RPA/internal/transport"
	"github.com/WW-AI-Lab/Agent-RPA/internal/transport/core"
	"github.com/WW-AI-Lab/Agent-RPA/internal/transport/lifecycle"
)

// fingerprintPkgFiles 返回 internal/fingerprint 的全部非测试 .go 源文件路径。
func fingerprintPkgFiles(t *testing.T) []string {
	t.Helper()
	dir := filepath.Join(moduleRoot(t), "internal", "fingerprint")
	all, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		t.Fatalf("glob fingerprint 包失败: %v", err)
	}
	var out []string
	for _, f := range all {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		out = append(out, f)
	}
	if len(out) == 0 {
		t.Fatal("internal/fingerprint 未找到源文件")
	}
	return out
}

// fileImports 用 go/parser 提取一个源文件的 import 路径集合。
func fileImports(t *testing.T, path string) []string {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
	if err != nil {
		t.Fatalf("解析 %s 失败: %v", path, err)
	}
	var imports []string
	for _, imp := range f.Imports {
		imports = append(imports, strings.Trim(imp.Path.Value, `"`))
	}
	return imports
}

// TestFingerprintI1NoForbiddenImports 守护 7.1 / I-1（design「Boundaries and Ownership」）：
// internal/fingerprint/** 只依赖 internal/transport/core 领域类型与标准库，绝不 import
// 任何具体驱动库、proto 生成 stub、drivers/ 代码或 LLM 包。
func TestFingerprintI1NoForbiddenImports(t *testing.T) {
	forbidden := []struct{ substr, reason string }{
		{"github.com/WW-AI-Lab/Agent-RPA/api/proto", "proto 生成 stub（proto↔领域转换须隔离在 internal/transport 适配层）"},
		{"github.com/WW-AI-Lab/Agent-RPA/drivers/", "驱动代码（派生是控制面单源，不得依赖驱动）"},
		{"github.com/playwright", "Playwright 驱动"},
		{"github.com/go-rod/", "Rod CDP 驱动"},
		{"github.com/chromedp/", "chromedp 驱动"},
		{"github.com/openai/", "LLM SDK"},
		{"github.com/anthropics/", "LLM SDK"},
	}
	allowedNonStd := map[string]bool{
		"github.com/WW-AI-Lab/Agent-RPA/internal/transport/core": true,
	}
	for _, path := range fingerprintPkgFiles(t) {
		for _, imp := range fileImports(t, path) {
			for _, f := range forbidden {
				if strings.Contains(imp, f.substr) {
					t.Errorf("%s import 了 %q（%s），违反 I-1", filepath.Base(path), imp, f.reason)
				}
			}
			// 任何 Agent-RPA 内部包除白名单外一律拒绝（守窄依赖边界）。
			if strings.HasPrefix(imp, "github.com/WW-AI-Lab/Agent-RPA/") && !allowedNonStd[imp] {
				t.Errorf("%s import 了非白名单内部包 %q；internal/fingerprint 只应依赖 internal/transport/core", filepath.Base(path), imp)
			}
		}
	}
}

// TestFingerprintI3NoRandomOrTimeSource 守护 7.2 / I-3（确定性）：派生路径不得 import
// 随机源（math/rand、crypto/rand）或时间源（time），否则字节级稳定不可能成立。
func TestFingerprintI3NoRandomOrTimeSource(t *testing.T) {
	banned := []string{"math/rand", "crypto/rand", "time"}
	for _, path := range fingerprintPkgFiles(t) {
		for _, imp := range fileImports(t, path) {
			for _, b := range banned {
				if imp == b {
					t.Errorf("%s import 了 %q：派生必须无随机源/时间源（I-3 字节级稳定）", filepath.Base(path), imp)
				}
			}
		}
	}
}

// TestFingerprintI3ByteStableCrossInstance 守护 7.2 / I-3：同 (profile, seed) 跨独立引擎
// 实例（模拟进程重启）派生逐字节一致；同 profile 不同 seed 派生不同。
func TestFingerprintI3ByteStableCrossInstance(t *testing.T) {
	id := core.Identity{Spec: core.IdentitySpec{Profile: "mac-m4-chrome-stable", Seed: "identity-A"}, Geo: core.Geo{Timezone: "America/Los_Angeles", Language: "en-US", Country: "US"}}

	a, err := fingerprint.NewEngine().Derive(id, nil)
	if err != nil {
		t.Fatalf("Derive: %v", err)
	}
	b, err := fingerprint.NewEngine().Derive(id, nil)
	if err != nil {
		t.Fatalf("Derive: %v", err)
	}
	ab, _ := json.Marshal(a)
	bb, _ := json.Marshal(b)
	if string(ab) != string(bb) {
		t.Fatal("同身份跨引擎实例派生字节不一致（I-3）")
	}

	other := id
	other.Spec.Seed = "identity-B"
	c, err := fingerprint.NewEngine().Derive(other, nil)
	if err != nil {
		t.Fatalf("Derive: %v", err)
	}
	cb, _ := json.Marshal(c)
	if string(ab) == string(cb) {
		t.Fatal("不同 seed 派生出相同指纹（未分离声誉）")
	}
}

// TestFingerprintI3CrossFacetCoherence 守护 7.3 / I-3（跨面自洽）：枚举 profile 集派生后
// 经自洽判据校验全部 coherent=true；人为篡改一面（Mac UA + Linux WebGL）判 coherent=false。
func TestFingerprintI3CrossFacetCoherence(t *testing.T) {
	e := fingerprint.NewEngine()
	profiles := []string{"mac-m4-chrome-stable", "mac-m3-chrome-stable", "win11-x64-chrome-stable", "linux-x64-chrome-stable"}
	for _, p := range profiles {
		for i := 0; i < 10; i++ {
			spec, err := e.Derive(core.Identity{Spec: core.IdentitySpec{Profile: p, Seed: string(rune('A' + i))}}, nil)
			if err != nil {
				t.Fatalf("Derive(%s): %v", p, err)
			}
			if coherent, notes := e.Criteria(fingerprint.ObservedFrom(spec, nil)); !coherent {
				t.Errorf("profile=%s 派生指纹判不自洽：%v", p, notes)
			}
		}
	}

	tampered := fingerprint.Observed{
		UserAgent:         "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0.0.0 Safari/537.36",
		UAPlatform:        "macOS",
		NavigatorPlatform: "MacIntel",
		WebGLRenderer:     "ANGLE (Mesa, llvmpipe (LLVM 15.0.7, 256 bits), OpenGL 4.5)",
	}
	if coherent, _ := e.Criteria(tampered); coherent {
		t.Error("Mac UA + Linux WebGL 篡改应判 coherent=false")
	}
}

// TestFingerprintI5NoSecretFields 守护 7.4 / I-5：FingerprintSpec 领域类型（含嵌套）字段名
// 无 cookies/localStorage/凭据；派生实例序列化无机密哨兵。机密只经 Vault/StateDir。
func TestFingerprintI5NoSecretFields(t *testing.T) {
	banned := []string{"cookie", "localstorage", "credential", "password", "secret", "token"}
	var walk func(rt reflect.Type, seen map[reflect.Type]bool)
	walk = func(rt reflect.Type, seen map[reflect.Type]bool) {
		if rt.Kind() == reflect.Ptr || rt.Kind() == reflect.Slice {
			rt = rt.Elem()
		}
		if rt.Kind() != reflect.Struct || seen[rt] {
			return
		}
		seen[rt] = true
		for i := 0; i < rt.NumField(); i++ {
			fld := rt.Field(i)
			lower := strings.ToLower(fld.Name)
			for _, b := range banned {
				if strings.Contains(lower, b) {
					t.Errorf("FingerprintSpec 树含疑似机密字段 %q（%s）", fld.Name, rt.Name())
				}
			}
			walk(fld.Type, seen)
		}
	}
	walk(reflect.TypeOf(fingerprint.FingerprintSpec{}), map[reflect.Type]bool{})

	// 派生实例序列化无机密哨兵（派生输入只有 (profile, seed)，本就无机密可泄漏）。
	spec, err := fingerprint.NewEngine().Derive(core.Identity{Spec: core.IdentitySpec{Profile: "mac-m4-chrome-stable", Seed: "identity-A"}}, nil)
	if err != nil {
		t.Fatalf("Derive: %v", err)
	}
	raw, _ := json.Marshal(spec)
	const sentinel = "S3cr3t-P@ssw0rd"
	if strings.Contains(string(raw), sentinel) {
		t.Error("派生指纹序列化含机密哨兵（不可能，除非引入机密输入）")
	}
}

// TestFingerprintGeoRejectPathUnchanged 守护 7.5：地理不可调和产 GeoMismatch，经启动接线
// （BuildLaunchRequest）+ fake 驱动，SelfCheck 报告 geo_consistent=false；控制面自检门
// 仍以既有 core.RejectGeoMismatch 拒启（不新增拒启原因、不新增自检门）。
func TestFingerprintGeoRejectPathUnchanged(t *testing.T) {
	// -- 驱动侧：携带 geo-mismatch 指纹 → fake SelfCheck geo_consistent=false。
	e := fingerprint.NewEngine()
	id := core.Identity{Spec: core.IdentitySpec{Profile: "mac-m4-chrome-stable", Seed: "identity-A"}, Geo: core.Geo{Timezone: "America/Los_Angeles", Language: "en-US", Country: "US"}}
	proxy := &core.ProxySpec{URL: "http://exit", Geo: core.Geo{Timezone: "Europe/London", Language: "en-GB", Country: "GB"}}
	req, err := transport.BuildLaunchRequest(e, id, core.TierT3, proxy)
	if err != nil {
		t.Fatalf("BuildLaunchRequest: %v", err)
	}
	if !req.GetFingerprint().GetGeo().GetMismatch() {
		t.Fatal("不可调和地理应标注 mismatch")
	}

	client := fake.NewHarness(t)
	ctx := context.Background()
	launch, err := client.LaunchSession(ctx, req)
	if err != nil {
		t.Fatalf("LaunchSession: %v", err)
	}
	sc, err := client.SelfCheck(ctx, &browsernode.SelfCheckRequest{Session: launch.GetSession()})
	if err != nil {
		t.Fatalf("SelfCheck: %v", err)
	}
	if sc.GetReport().GetGeoConsistent() {
		t.Error("geo-mismatch 指纹的 SelfCheck 应报告 geo_consistent=false")
	}
	if !sc.GetReport().GetCoherent() {
		t.Error("geo-mismatch 不应污染 coherent（跨面仍自洽）")
	}

	// -- 控制面：这样的报告经既有自检门 → GeoMismatch 拒启（路径不变）。
	node := core.NewFakeNode()
	node.SelfCheckFunc = func(core.SessionHandle) (core.CoherenceReport, error) {
		return core.CoherenceReport{Coherent: true, GeoConsistent: false, Notes: []string{"geo mismatch"}}, nil
	}
	mgr := lifecycle.New(node, core.DefaultRuntimeConfig(), discardLogger())
	_, err = mgr.Launch(ctx, id, core.TierT3, proxy)
	if err == nil {
		t.Fatal("geo 不一致应拒启")
	}
	if reason, ok := core.RejectReasonOf(err); !ok || reason != core.RejectGeoMismatch {
		t.Errorf("拒启原因 = (%v,%v)，want GeoMismatch", reason, ok)
	}
}

// TestFingerprintContractBackwardCompatible 守护 7.6：LaunchSessionRequest 未携带
// FingerprintSpec（字段缺省）时与字段追加前等价；proto 演进 lint（既有字段编号不变、
// fingerprint 为追加字段号 4）。
func TestFingerprintContractBackwardCompatible(t *testing.T) {
	// 未携带 = 既有语义：不填充 fingerprint 的请求序列化后不含 fingerprint 字节，
	// 且与完全不设置该字段的请求逐字节相等。
	base := &browsernode.LaunchSessionRequest{
		Identity: &browsernode.IdentitySpec{Profile: "p", Seed: "s"},
		Tier:     browsernode.Tier_TIER_T2,
	}
	withNil := &browsernode.LaunchSessionRequest{
		Identity:    &browsernode.IdentitySpec{Profile: "p", Seed: "s"},
		Tier:        browsernode.Tier_TIER_T2,
		Fingerprint: nil,
	}
	bb, _ := proto.Marshal(base)
	nb, _ := proto.Marshal(withNil)
	if string(bb) != string(nb) {
		t.Error("未携带 FingerprintSpec 的请求应与字段追加前逐字节等价")
	}

	// proto lint：既有字段编号 identity=1/tier=2/proxy=3 不变，fingerprint 为追加号 4。
	content := loadBrowserNodeProto(t)
	body := extractMessageBody(t, content, "LaunchSessionRequest")
	for _, want := range []string{"identity = 1", "tier = 2", "proxy = 3", "fingerprint = 4"} {
		if !strings.Contains(body, want) {
			t.Errorf("LaunchSessionRequest 缺少字段编号声明 %q", want)
		}
	}
}

// TestFingerprintSeedNamespaceIsolation 守护 7.7 / D9：引入行为面 sub-seed 命名空间（stub）
// 后指纹面派生输出逐字节不变；指纹派生不产出任何行为参数字段。
func TestFingerprintSeedNamespaceIsolation(t *testing.T) {
	e := fingerprint.NewEngine()
	id := core.Identity{Spec: core.IdentitySpec{Profile: "mac-m4-chrome-stable", Seed: "identity-A"}}

	before, err := e.Derive(id, nil)
	if err != nil {
		t.Fatalf("Derive: %v", err)
	}
	// 模拟 behavior-synthesis 引入：在 behavior 命名空间做任意派生（stub），
	// 它使用与指纹面隔离的命名空间，故不应移动指纹面任何字节。
	_ = fingerprint.BehaviorSubSeedStub(id.Spec.Seed)
	after, err := e.Derive(id, nil)
	if err != nil {
		t.Fatalf("Derive: %v", err)
	}
	bb, _ := json.Marshal(before)
	ab, _ := json.Marshal(after)
	if string(bb) != string(ab) {
		t.Fatal("引入行为面命名空间后指纹派生字节改变（D9 隔离失效）")
	}

	// 指纹派生结构不含行为参数字段（hand/tremor/wpm/scrollStyle 属 behavior-synthesis）。
	behaviorFields := []string{"hand", "tremor", "wpm", "scroll", "scrollstyle"}
	rt := reflect.TypeOf(fingerprint.FingerprintSpec{})
	for i := 0; i < rt.NumField(); i++ {
		lower := strings.ToLower(rt.Field(i).Name)
		for _, bf := range behaviorFields {
			if strings.Contains(lower, bf) {
				t.Errorf("FingerprintSpec 含行为参数字段 %q（应属 behavior-synthesis）", rt.Field(i).Name)
			}
		}
	}
}

// TestFingerprintRollbackDecoupling 守护 7.9（回滚验证）：适配层停止填充 fingerprint 后
// 请求回退占位语义（BuildLaunchRequest(nil)→无指纹）；profile/lifecycle/pool 三切片不
// import internal/fingerprint（零改动、结构解耦，移除 internal/fingerprint 无副作用）。
func TestFingerprintRollbackDecoupling(t *testing.T) {
	// 回滚路径：engine=nil → 不填充指纹（既有占位语义）。
	req, err := transport.BuildLaunchRequest(nil, core.Identity{Spec: core.IdentitySpec{Profile: "mac-m4-chrome-stable", Seed: "s"}}, core.TierT2, nil)
	if err != nil {
		t.Fatalf("BuildLaunchRequest(nil): %v", err)
	}
	if req.GetFingerprint() != nil {
		t.Error("回滚路径不应填充指纹")
	}

	// 解耦断言：三切片源文件不 import internal/fingerprint（零改动、可无副作用移除）。
	importRe := regexp.MustCompile(`github.com/WW-AI-Lab/Agent-RPA/internal/fingerprint`)
	for _, pkg := range []string{"profile", "lifecycle", "pool"} {
		dir := filepath.Join(moduleRoot(t), "internal", "transport", pkg)
		files, _ := filepath.Glob(filepath.Join(dir, "*.go"))
		for _, f := range files {
			data, err := os.ReadFile(f)
			if err != nil {
				t.Fatalf("读取 %s 失败: %v", f, err)
			}
			if importRe.Match(data) {
				t.Errorf("%s 依赖 internal/fingerprint，违反三切片零改动/解耦", filepath.Base(f))
			}
		}
	}
}
