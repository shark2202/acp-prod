package supervisor

import "testing"

// a1Implemented 在 A1 实现后置 true。
const a1Implemented = false

func TestAcceptance_V1(t *testing.T) {
	const criterion = "V1（FR-S1）：并发对同一会话 Prompt，同一时刻至多一个 `running` turn；进程数与会话数对应。"
	if !a1Implemented {
		t.Skipf("A0-6 deferred: criterion %s", criterion)
	}
	// TODO: 真实断言；启用前若未实现必须失败（红），不得空过。
	t.Fatalf("criterion not yet asserted: %s", criterion)
}
