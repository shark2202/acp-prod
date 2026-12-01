package turn

import "testing"

// a1Implemented 在 A1 实现后置 true。
const a1Implemented = false

func TestAcceptance_Q1(t *testing.T) {
	const criterion = "Q1（FR-T2）：默认深度 32；第 33 条返回 `429 queue_full` 且带 `retry_after`；同一会话永不并发执行两回合。"
	if !a1Implemented {
		t.Skipf("A0-6 deferred: criterion %s", criterion)
	}
	// TODO: 真实断言；启用前若未实现必须失败（红），不得空过。
	t.Fatalf("criterion not yet asserted: %s", criterion)
}
