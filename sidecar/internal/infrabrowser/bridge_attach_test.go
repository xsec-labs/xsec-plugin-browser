package browser

import (
	"errors"
	"testing"
)

// countingBridge records how many times it was closed, to see whether a bridge was left behind. Its process never
// exits, so Exited never closes.
type countingBridge struct{ closes int }

func (b *countingBridge) Close()                  { b.closes++ }
func (b *countingBridge) CloseChecked() error     { b.closes++; return nil }
func (b *countingBridge) Exited() <-chan struct{} { return nil }

// 一个会话只挂一个桥：第二个桥被拒绝，已经挂着的那个不受影响。
func TestAttachBridgeAcceptsOnlyOneBridge(t *testing.T) {
	h := &Handle{}
	first := &countingBridge{}
	if err := h.AttachBridge(first); err != nil {
		t.Fatalf("first attach: %v", err)
	}
	if h.AttachedBridge() != Bridge(first) {
		t.Fatal("AttachedBridge after a successful attach is not the attached bridge")
	}
	if err := h.AttachBridge(&countingBridge{}); !errors.Is(err, ErrBridgeAttached) {
		t.Fatalf("second attach: got %v; want ErrBridgeAttached", err)
	}
	if first.closes != 0 {
		t.Fatalf("the attached bridge was closed by a refused attach (%d closes)", first.closes)
	}
}

// 摘桥只摘掉仍然挂着的那一个；摘掉之后会话可以再挂一个。摘桥本身不关桥，关桥由调用方负责。
func TestDetachBridgeRemovesOnlyTheAttachedBridge(t *testing.T) {
	h := &Handle{}
	attached := &countingBridge{}
	stranger := &countingBridge{}
	if err := h.AttachBridge(attached); err != nil {
		t.Fatalf("attach: %v", err)
	}
	if h.DetachBridge(stranger) {
		t.Fatal("DetachBridge removed a bridge that is not attached")
	}
	if !h.DetachBridge(attached) {
		t.Fatal("DetachBridge did not remove the attached bridge")
	}
	if h.AttachedBridge() != nil {
		t.Fatal("a bridge is still attached after DetachBridge")
	}
	if h.DetachBridge(attached) {
		t.Fatal("a second DetachBridge reported success")
	}
	if attached.closes != 0 {
		t.Fatalf("DetachBridge closed the bridge (%d closes); the caller closes it", attached.closes)
	}
	if err := h.AttachBridge(stranger); err != nil {
		t.Fatalf("attach after detach: %v", err)
	}
}

// 会话开始关闭之后不再接受新桥，否则这个桥会留到会话之外。
func TestAttachBridgeRefusedOnceTheSessionIsClosing(t *testing.T) {
	h := &Handle{}
	h.Kill()
	if err := h.AttachBridge(&countingBridge{}); !errors.Is(err, ErrSessionClosing) {
		t.Fatalf("attach after kill: got %v; want ErrSessionClosing", err)
	}
	if h.AttachedBridge() != nil {
		t.Fatal("a refused attach left a bridge on the session")
	}
}
