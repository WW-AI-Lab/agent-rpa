package fake_test

import (
	"testing"

	"Agent-RPA/api/proto/contracttest"
	"Agent-RPA/drivers/fake"
)

// TestFakeSatisfiesContract 是 I-1（驱动可替换）的可复跑接入点：
// 把 fake 的 NewHarness 喂给实现无关的契约套件。未来接入真实驱动时，
// 只需在其包内写等价的一行——换 harness 即换被测驱动，套件无需改动。
func TestFakeSatisfiesContract(t *testing.T) {
	contracttest.RunContractSuite(t, fake.NewHarness)
}
