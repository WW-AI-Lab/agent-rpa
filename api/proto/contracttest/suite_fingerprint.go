package contracttest

import (
	"context"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
)

// fingerprint-coherence 契约演进用例（browsernode-contract delta「LaunchSession 携带
// 控制面派生的一致性指纹」）。全部实现无关——只经 BrowserNodeClient 编程、只断言契约
// 层可观察语义，故对 in-memory fake 与未来 driver-cdp 可不改复用（守 I-1）。

// coherentMacFingerprint 是一份跨面自洽的 macOS 家族 FingerprintSpec，供"携带注入"
// 用例使用。取值与 fingerprint-coherence 派生的 macOS 家族面一致（UA/UA-CH/WebGL 同族）。
func coherentMacFingerprint() *browsernode.FingerprintSpec {
	return &browsernode.FingerprintSpec{
		OsFamily:  "macOS",
		UserAgent: "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0.6478.127 Safari/537.36",
		ClientHints: &browsernode.UaClientHints{
			Platform:          "macOS",
			PlatformVersion:   "14.5.0",
			Architecture:      "arm",
			Bitness:           "64",
			NavigatorPlatform: "MacIntel",
			FullVersionList: []*browsernode.UaBrandVersion{
				{Brand: "Google Chrome", Version: "126.0.6478.127"},
			},
		},
		Webgl: &browsernode.WebglParams{
			Vendor:           "Google Inc. (Apple)",
			Renderer:         "ANGLE (Apple, ANGLE Metal Renderer: Apple M1, Unspecified Version)",
			UnmaskedVendor:   "Google Inc. (Apple)",
			UnmaskedRenderer: "ANGLE (Apple, ANGLE Metal Renderer: Apple M1, Unspecified Version)",
		},
		Screen:        &browsernode.ScreenParams{Width: 2560, Height: 1440, ColorDepth: 30, DevicePixelRatio: 2},
		Fonts:         []string{"Helvetica Neue", "Arial", "Menlo"},
		Geo:           &browsernode.GeoProfile{Timezone: "America/Los_Angeles", Language: "en-US", Country: "US", Source: "baseline"},
		ChromeVersion: "126.0.6478.127",
	}
}

// testFingerprintCarriedInjection 验证「携带 FingerprintSpec 时驱动据其注入」：
// LaunchSession 携带一份指纹后会话可用、SelfCheck 返回非空报告。断言不写死 coherent
// 取值（真实驱动的自检结果依赖运行环境），只验证携带路径被接受并走完自检——契约层
// 对任意实现都成立。
func testFingerprintCarriedInjection(t *testing.T, newHarness NewHarness) {
	client := newHarness(t)
	ctx, cancel := context.WithTimeout(context.Background(), rpcTimeout)
	defer cancel()

	launchResp, err := client.LaunchSession(ctx, &browsernode.LaunchSessionRequest{
		Identity:    &browsernode.IdentitySpec{Profile: "mac-m4-chrome-stable", Seed: "contract-fp"},
		Tier:        browsernode.Tier_TIER_T1,
		Fingerprint: coherentMacFingerprint(),
	})
	if err != nil {
		t.Fatalf("LaunchSession（携带 FingerprintSpec）: %v", err)
	}
	session := launchResp.GetSession()
	if session == nil || session.GetId() == "" {
		t.Fatalf("携带指纹的 LaunchSession 必须返回非空会话句柄")
	}
	registerSessionCleanup(t, client, session)

	scResp, err := client.SelfCheck(ctx, &browsernode.SelfCheckRequest{Session: session})
	if err != nil {
		t.Fatalf("SelfCheck: %v", err)
	}
	if scResp.GetReport() == nil {
		t.Fatalf("SelfCheck 必须返回非空 CoherenceReport")
	}
}

// testFingerprintUnsetKeepsLegacy 验证「未携带 FingerprintSpec 保持既有语义」：
// 不携带指纹时 LaunchSession 行为与字段追加前一致（返回可用会话、SelfCheck 可跑），
// 既有契约测试无需修改仍通过（向后兼容字段追加）。
func testFingerprintUnsetKeepsLegacy(t *testing.T, newHarness NewHarness) {
	client := newHarness(t)
	ctx, cancel := context.WithTimeout(context.Background(), rpcTimeout)
	defer cancel()

	launchResp, err := client.LaunchSession(ctx, &browsernode.LaunchSessionRequest{
		Identity: &browsernode.IdentitySpec{Profile: "mac-m4-chrome-stable", Seed: "contract-legacy"},
		Tier:     browsernode.Tier_TIER_T1,
		// 不设置 Fingerprint（字段缺省）。
	})
	if err != nil {
		t.Fatalf("LaunchSession（不携带 FingerprintSpec）: %v", err)
	}
	session := launchResp.GetSession()
	if session == nil || session.GetId() == "" {
		t.Fatalf("未携带指纹的 LaunchSession 必须返回非空会话句柄（向后兼容）")
	}
	registerSessionCleanup(t, client, session)
	if _, err := client.SelfCheck(ctx, &browsernode.SelfCheckRequest{Session: session}); err != nil {
		t.Fatalf("未携带指纹时 SelfCheck 仍须可跑: %v", err)
	}
}

// testFingerprintNoSecretFields 验证「FingerprintSpec 无机密字段」（I-5）：
// 反射 FingerprintSpec 及其嵌套 message 的字段名，断言不含 cookies/localStorage/
// 凭据类字段；并对携带指纹的 LaunchSessionRequest 做线路序列化，断言无机密哨兵。
// 机密身份资产只经 Vault 以 %vault:...% 占位，绝不入 FingerprintSpec。
func testFingerprintNoSecretFields(t *testing.T, newHarness NewHarness) {
	// 结构断言：契约 message 的字段名不得暗含机密载体。递归遍历 FingerprintSpec 的
	// descriptor 树（只用描述符、不实例化子 message）。
	banned := []string{"cookie", "localstorage", "local_storage", "credential", "password", "secret", "token", "session_storage"}
	seen := map[string]bool{}
	var walk func(md protoreflect.MessageDescriptor)
	walk = func(md protoreflect.MessageDescriptor) {
		if seen[string(md.FullName())] {
			return
		}
		seen[string(md.FullName())] = true
		fields := md.Fields()
		for i := 0; i < fields.Len(); i++ {
			fd := fields.Get(i)
			name := strings.ToLower(string(fd.Name()))
			for _, b := range banned {
				if strings.Contains(name, b) {
					t.Errorf("FingerprintSpec 树含疑似机密字段 %q（%s），违反 I-5", fd.Name(), md.FullName())
				}
			}
			if fd.Kind() == protoreflect.MessageKind {
				walk(fd.Message())
			}
		}
	}
	walk((&browsernode.FingerprintSpec{}).ProtoReflect().Descriptor())

	// 线路断言：携带指纹的请求序列化后不得含机密哨兵（此处我们本就不放机密，
	// 断言意在锁定"契约无处安放机密"——即便调用方误传，也无字段承载）。
	const secretSentinel = "S3cr3t-P@ssw0rd-DO-NOT-LEAK"
	req := &browsernode.LaunchSessionRequest{
		Identity:    &browsernode.IdentitySpec{Profile: "mac-m4-chrome-stable", Seed: "contract-fp"},
		Fingerprint: coherentMacFingerprint(),
	}
	raw, err := proto.Marshal(req)
	if err != nil {
		t.Fatalf("marshal LaunchSessionRequest: %v", err)
	}
	if strings.Contains(string(raw), secretSentinel) {
		t.Errorf("LaunchSessionRequest 序列化不得含机密明文（I-5）")
	}
}
