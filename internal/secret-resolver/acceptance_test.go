package secret

import "testing"

// a1Implemented 在 A1 实现后置 true。
const a1Implemented = false

func TestAcceptance_K5(t *testing.T) {
	const criterion = "K5：`env:` 缺失 → `secret_unresolved` 且**不回落**明文/空/默认（fail closed）；启动必需密钥失败则拒绝启动。"
	if !a1Implemented {
		t.Skipf("A0-6 deferred: criterion %s", criterion)
	}
	// TODO: 真实断言；启用前若未实现必须失败（红），不得空过。
	t.Fatalf("criterion not yet asserted: %s", criterion)
}
