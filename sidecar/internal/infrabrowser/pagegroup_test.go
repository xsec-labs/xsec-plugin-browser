package browser

import (
	"errors"
	"testing"
)

func ptr[T any](v T) *T { return &v }

// 对应 page_group.rs 的 groups_share_pages。
func TestGroupsSharePages(t *testing.T) {
	r := NewPageGroupRegistry()
	r.CreateGroup("A", "subA")
	r.CreateGroup("B", "subB")
	mustAdd(t, r, "A", "pageA", nil)
	mustAdd(t, r, "B", "pageB", nil)
	if got, _ := r.ResolveTarget("A", nil); got != "pageA" {
		t.Fatalf("A current = %q", got)
	}
	if got, _ := r.ResolveTarget("B", nil); got != "pageB" {
		t.Fatalf("B current = %q", got)
	}
	// A 可以显式解析并操作 B 名下的页面。
	if got, err := r.ResolveTarget("A", ptr("pageB")); err != nil || got != "pageB" {
		t.Fatalf("A→pageB = %q, %v", got, err)
	}
}

func mustAdd(t *testing.T, r *PageGroupRegistry, group, page string, opener *string) string {
	t.Helper()
	g, err := r.AddPage(group, page, opener)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

// 对应 switching_current_accepts_shared_page。
func TestSwitchingCurrentAcceptsSharedPage(t *testing.T) {
	r := NewPageGroupRegistry()
	r.CreateGroup("A", "subA")
	r.CreateGroup("B", "subB")
	mustAdd(t, r, "A", "p1", nil)
	mustAdd(t, r, "B", "p2", nil)
	if got, _ := r.ResolveTarget("A", nil); got != "p1" {
		t.Fatal(got)
	}
	if err := r.SetCurrent("A", "p1"); err != nil {
		t.Fatal(err)
	}
	if err := r.SetCurrent("A", "p2"); err != nil {
		t.Fatal(err)
	}
	if got, _ := r.ResolveTarget("A", nil); got != "p2" {
		t.Fatal(got)
	}
	// 只有未知页面失败。
	if err := r.SetCurrent("A", "nope"); err == nil {
		t.Fatal("unknown page accepted")
	}
}

// 对应 popup_inherits_opener_group。
func TestPopupInheritsOpenerGroup(t *testing.T) {
	r := NewPageGroupRegistry()
	r.CreateGroup("A", "subA")
	r.CreateGroup("B", "subB")
	mustAdd(t, r, "A", "pageA", nil)
	// pageA 打开的弹窗即使传了错的 group_id 也加入 A 组。
	if g := mustAdd(t, r, "B", "popupA1", ptr("pageA")); g != "A" {
		t.Fatalf("group = %q", g)
	}
	if g, _ := r.GroupOfPage("popupA1"); g != "A" {
		t.Fatalf("owner = %q", g)
	}
	if got, _ := r.ResolveTarget("A", nil); got != "popupA1" {
		t.Fatal(got)
	}
	// B 不受影响。
	if _, err := r.ResolveTarget("B", nil); err == nil {
		t.Fatal("B has a current page")
	}
}

// 对应 removing_current_promotes_another。
func TestRemovingCurrentPromotesAnother(t *testing.T) {
	r := NewPageGroupRegistry()
	r.CreateGroup("A", "subA")
	mustAdd(t, r, "A", "p1", nil)
	mustAdd(t, r, "A", "p2", nil)
	r.RemovePage("p2")
	if got, _ := r.ResolveTarget("A", nil); got != "p1" {
		t.Fatal(got)
	}
	r.RemovePage("p1")
	_, err := r.ResolveTarget("A", nil)
	var ge *PageGroupError
	if !errors.As(err, &ge) || ge.Kind != ErrNoCurrentPage {
		t.Fatalf("err = %v", err)
	}
}

// 对应 context_ops_are_shared。
func TestContextOpsAreShared(t *testing.T) {
	if !CanRunContextOp(RoleParent) || !CanRunContextOp(RoleSub) {
		t.Fatal("context ops must be shared")
	}
	r := NewPageGroupRegistry()
	if r.EnsureContextOp(RoleParent) != nil || r.EnsureContextOp(RoleSub) != nil {
		t.Fatal("EnsureContextOp failed")
	}
}

// 对应 unknown_group_errors，并钉住错误文字（Rust 的 thiserror 文案）。
func TestUnknownGroupErrors(t *testing.T) {
	r := NewPageGroupRegistry()
	_, err := r.AddPage("ghost", "p", nil)
	var ge *PageGroupError
	if !errors.As(err, &ge) || ge.Kind != ErrNoGroup || err.Error() != "page group not found: ghost" {
		t.Fatalf("AddPage err = %v", err)
	}
	if _, err := r.ResolveTarget("ghost", nil); !errors.As(err, &ge) || ge.Kind != ErrNoGroup {
		t.Fatalf("ResolveTarget err = %v", err)
	}
	r.CreateGroup("A", "o")
	_, err = r.ResolveTarget("A", ptr("zzz"))
	if want := "page zzz does not exist in the shared browser (requested by group A)"; err == nil || err.Error() != want {
		t.Fatalf("err = %v, want %q", err, want)
	}
	if _, err := r.ResolveTarget("A", nil); err == nil || err.Error() != "no current page in group A" {
		t.Fatalf("err = %v", err)
	}
}
