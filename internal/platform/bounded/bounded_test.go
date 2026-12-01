package bounded

import (
	"context"
	"testing"
	"time"
)

// 有界：Push 超过容量即返回 false，不阻塞、不扩容。
func TestQueueBound(t *testing.T) {
	q := NewQueue[int](2)
	if !q.Push(1) || !q.Push(2) {
		t.Fatal("first two pushes must succeed")
	}
	if q.Push(3) {
		t.Fatal("push beyond capacity must return false")
	}
	if q.Len() != 2 {
		t.Fatalf("len=%d want 2", q.Len())
	}
	if v, ok := q.Pop(); !ok || v != 1 {
		t.Fatalf("FIFO order broken: %v %v", v, ok)
	}
	q.Close()
	if q.Push(4) {
		t.Fatal("push after close must return false")
	}
	// buffered items remain drainable after close
	if _, ok := q.Pop(); !ok {
		t.Fatal("buffered item must remain drainable after close")
	}
}

// 有界与超时：WithTimeout 在 d<=0 时仍返回可用的 cancel。
func TestWithTimeout(t *testing.T) {
	ctx, cancel := WithTimeout(context.Background(), 0)
	defer cancel()
	if _, ok := ctx.Deadline(); ok {
		t.Fatal("d<=0 must not set a deadline")
	}
	ctx2, cancel2 := WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel2()
	if _, ok := ctx2.Deadline(); !ok {
		t.Fatal("d>0 must set a deadline")
	}
}
