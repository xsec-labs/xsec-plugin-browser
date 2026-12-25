package browser

// RejectReparseAncestors reports a Windows reparse point among the ancestors of path. The browser MCP sidecar checks
// its storage roots with it before creating anything below them. On other platforms it is a no-op.
func RejectReparseAncestors(path string) error {
	return rejectReparseAncestors(path)
}
