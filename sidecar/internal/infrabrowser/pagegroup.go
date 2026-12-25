package browser

import (
	"fmt"
	"sync"
)

// 这个文件是 crates/xsec-browser/src/page_group.rs 的 Go 移植。
//
// 页面组只是共享 BrowserContext 之上的路由标签：一个 browser_session_id 是一个共享的 BrowserContext
// （共享 cookie、localStorage、登录态），每个子 Agent 一个页面组，只用于调度和归属，
// 每个组都能看见、操作每个页面。注册表记录每个标签的“当前页”偏好和页面归属，但从不把它们当访问控制边界。

// PageGroupRole 是调用方在上下文范围内能做什么的角色。
type PageGroupRole int

const (
	RoleParent PageGroupRole = iota
	RoleSub
)

// CanRunContextOp：共享会话里两种角色都可以做上下文级操作。
func CanRunContextOp(PageGroupRole) bool { return true }

// PageGroupError 是页面组注册表的错误，文字与 Rust 的 GroupError 一致。
type PageGroupError struct {
	Kind  PageGroupErrorKind
	Group string
	Page  string
}

// PageGroupErrorKind 对应 Rust 的 GroupError 变体。
type PageGroupErrorKind int

const (
	ErrNoGroup PageGroupErrorKind = iota
	ErrNoCurrentPage
	ErrPageNotInGroup
)

func (e *PageGroupError) Error() string {
	switch e.Kind {
	case ErrNoGroup:
		return "page group not found: " + e.Group
	case ErrNoCurrentPage:
		return "no current page in group " + e.Group
	default:
		return fmt.Sprintf("page %s does not exist in the shared browser (requested by group %s)", e.Page, e.Group)
	}
}

type pageGroup struct {
	owner   string
	current *string
	pages   []string
}

// PageGroupRegistry 是一个共享浏览器会话的页面组注册表，并发安全。
type PageGroupRegistry struct {
	mu     sync.Mutex
	groups map[string]*pageGroup
	// pageOwner：page_id -> group_id，用于弹窗继承和归属检查。
	pageOwner map[string]string
}

// NewPageGroupRegistry 构造空注册表。
func NewPageGroupRegistry() *PageGroupRegistry {
	return &PageGroupRegistry{groups: map[string]*pageGroup{}, pageOwner: map[string]string{}}
}

// CreateGroup 创建（或重置所有者）一个由 owner 拥有的组；对 groupID 幂等。
func (r *PageGroupRegistry) CreateGroup(groupID, owner string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	g, ok := r.groups[groupID]
	if !ok {
		g = &pageGroup{}
		r.groups[groupID] = g
	}
	g.owner = owner
}

// GroupExists 报告组是否存在。
func (r *PageGroupRegistry) GroupExists(groupID string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, ok := r.groups[groupID]
	return ok
}

// AddPage 把页面登记进组并设为该组当前页。openerPage 非空表示这是弹窗或新标签：新页面继承 opener 的组，
// groupID 被忽略。返回真正登记进的组。
func (r *PageGroupRegistry) AddPage(groupID, pageID string, openerPage *string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	target := groupID
	if openerPage != nil {
		owner, ok := r.pageOwner[*openerPage]
		if !ok {
			return "", &PageGroupError{Kind: ErrPageNotInGroup, Group: groupID, Page: *openerPage}
		}
		target = owner
	}
	g, ok := r.groups[target]
	if !ok {
		return "", &PageGroupError{Kind: ErrNoGroup, Group: target}
	}
	found := false
	for _, p := range g.pages {
		if p == pageID {
			found = true
			break
		}
	}
	if !found {
		g.pages = append(g.pages, pageID)
	}
	cur := pageID
	g.current = &cur
	r.pageOwner[pageID] = target
	return target, nil
}

// SetCurrent 切换组的当前页；共享浏览器里的任何页面都有效。
func (r *PageGroupRegistry) SetCurrent(groupID, pageID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	g, ok := r.groups[groupID]
	if !ok {
		return &PageGroupError{Kind: ErrNoGroup, Group: groupID}
	}
	if _, ok := r.pageOwner[pageID]; !ok {
		return &PageGroupError{Kind: ErrPageNotInGroup, Group: groupID, Page: pageID}
	}
	cur := pageID
	g.current = &cur
	return nil
}

// ResolveTarget 解析工具该操作哪个页面：显式给出的共享 page_id，或没给时组的当前页偏好。
func (r *PageGroupRegistry) ResolveTarget(groupID string, pageID *string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	g, ok := r.groups[groupID]
	if !ok {
		return "", &PageGroupError{Kind: ErrNoGroup, Group: groupID}
	}
	if pageID != nil {
		if _, ok := r.pageOwner[*pageID]; ok {
			return *pageID, nil
		}
		return "", &PageGroupError{Kind: ErrPageNotInGroup, Group: groupID, Page: *pageID}
	}
	if g.current == nil {
		return "", &PageGroupError{Kind: ErrNoCurrentPage, Group: groupID}
	}
	return *g.current, nil
}

// RemovePage 移除一个页面（关闭的标签）。它是某组的当前页时，提升该组最后一个页面。
func (r *PageGroupRegistry) RemovePage(pageID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.pageOwner[pageID]; !ok {
		return
	}
	delete(r.pageOwner, pageID)
	for _, g := range r.groups {
		kept := g.pages[:0]
		for _, p := range g.pages {
			if p != pageID {
				kept = append(kept, p)
			}
		}
		g.pages = kept
		if g.current != nil && *g.current == pageID {
			g.current = nil
			if n := len(g.pages); n > 0 {
				last := g.pages[n-1]
				g.current = &last
			}
		}
	}
}

// GroupOfPage 返回页面所属的组（路由弹窗、网络和控制台记录用）。
func (r *PageGroupRegistry) GroupOfPage(pageID string) (string, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	g, ok := r.pageOwner[pageID]
	return g, ok
}

// EnsureContextOp：每种任务角色都允许上下文级操作。
func (r *PageGroupRegistry) EnsureContextOp(PageGroupRole) error { return nil }
