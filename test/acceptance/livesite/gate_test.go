package livesite

import (
	"os"
	"testing"
)

// TestLiveSiteGateDefaultsOff 是默认测试门：未显式置 1 时在任何本地前置检查、
// daemon 构建或浏览器拉起之前跳过。
func TestLiveSiteGateDefaultsOff(t *testing.T) {
	if os.Getenv(liveSiteGateEnv) != "1" {
		t.Skip("真实站点验收默认跳过；设 PRAXIS_LIVESITE_ACCEPTANCE=1 后运行")
	}
}
