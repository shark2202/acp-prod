package agent

import "testing"

// a1Implemented 在 A1 实现后置 true。
const a1Implemented = false

func TestAcceptance_A1(t *testing.T) {
	const criterion = "A1（FR-S2）：stdio NDJSON 分帧正确；超大帧与 EOF 不崩溃；stderr 不污染 stdout 协议流。"
	if !a1Implemented {
		t.Skipf("A0-6 deferred: criterion %s", criterion)
	}
	// TODO: 真实断言；启用前若未实现必须失败（红），不得空过。
	t.Fatalf("criterion not yet asserted: %s", criterion)
}
