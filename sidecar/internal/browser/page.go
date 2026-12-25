package browser

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	infrabrowser "github.com/xsec-labs/xsec-plugin-browser/sidecar/internal/infrabrowser"
)

// maxDocumentBytes bounds one screenshot or PDF, decoded.
const maxDocumentBytes = 16 << 20

// pageCall runs one page-scoped tool on a session's Playwright bridge. Hosted calls first resolve the page group, and
// document results may be saved as evidence.
func (s *Server) pageCall(ctx context.Context, handle, tool string, args map[string]any) (any, error) {
	id, err := sessionIDArg(args)
	if err != nil {
		return nil, err
	}
	session, err := s.knownSession(ctx, handle, id)
	if err != nil {
		return nil, err
	}
	hosted := s.cfg.Mode.IsHosted()
	if hosted {
		group, err := s.cfg.Mode.Call(detached(ctx), handle, "browser.page-group.resolve", map[string]any{
			"browser_session_id": id,
			"tool":               tool,
			"page_id":            args["page_id"],
		})
		if err != nil {
			return nil, err
		}
		if err := applyPageGroup(args, group); err != nil {
			return nil, err
		}
	}
	requestedInline := args["include_data"] == true
	saveAsEvidence := isDocumentTool(tool) && args["save_as_evidence"] == true
	if saveAsEvidence {
		args["include_data"] = true
	}
	bridge, err := s.bridgeFor(id)
	if err != nil {
		return nil, fmt.Errorf("browser_bridge_failed: %w", err)
	}
	result, err := bridge.Call(tool, args)
	if err != nil {
		return nil, fmt.Errorf("browser_action_failed: %w", err)
	}
	if isDocumentTool(tool) {
		if err := enforceDocumentSize(tool, result); err != nil {
			return nil, err
		}
	}
	if saveAsEvidence {
		// The Host keeps one pending upload per browser session, and a later begin supersedes an earlier one, so saves
		// on one session run one at a time. The bridge call above stays outside this lock.
		if err := func() error {
			session.evidenceMu.Lock()
			defer session.evidenceMu.Unlock()
			return s.saveDocument(ctx, handle, tool, args, result)
		}(); err != nil {
			return nil, err
		}
		if !requestedInline {
			payload, err := resultPayloadMut(result)
			if err != nil {
				return nil, err
			}
			delete(payload, documentDataKey(tool))
			payload["data_omitted"] = true
		}
	}
	if hosted {
		if page, ok := observedPageID(tool, result); ok {
			if _, err := s.cfg.Mode.Call(detached(ctx), handle, "browser.page-group.resolve", map[string]any{
				"browser_session_id": id,
				"tool":               tool,
				"observed_page_id":   page,
			}); err != nil {
				return nil, err
			}
		}
	}
	return stripRoutingMetadata(result), nil
}

// bridgeFor returns the session's bridge, attaching it on first use. A Host-owned session attaches to the Host's CDP port
// with the proxy credentials it was given. A standalone session's bridge is registered on its Chrome handle, so a checked
// close reaches it.
func (s *Server) bridgeFor(id string) (bridgeConn, error) {
	session, ok := s.session(id)
	if !ok {
		return nil, errors.New("browser_session_not_found")
	}
	session.bridgeMu.Lock()
	defer session.bridgeMu.Unlock()
	if session.bridge != nil {
		return session.bridge, nil
	}
	if session.hostOwned {
		bridge, err := s.dial(session.cdpPort, session.proxyAuth)
		if err != nil {
			return nil, err
		}
		session.bridge = bridge
		if session.probe != nil {
			session.probe.attach(bridge)
		}
		return bridge, nil
	}
	launched, err := s.manager.Get(id)
	if err != nil {
		return nil, fmt.Errorf("browser_session_unhealthy: %w", err)
	}
	bridge, err := s.dial(int(launched.CdpPort), launched.ProxyAuthCredentials())
	if err != nil {
		return nil, err
	}
	session.bridge = bridge
	launched.SetBridge(bridge)
	return bridge, nil
}

// dialBridge connects the production Node bridge. The typed nil check keeps a failed dial from looking attached.
func dialBridge(cdpPort int, proxy *infrabrowser.ProxyAuth) (bridgeConn, error) {
	bridge, err := ConnectBridge(cdpPort, proxy)
	if err != nil {
		return nil, err
	}
	return bridge, nil
}

// applyPageGroup folds the Host's page-group resolution into the call's arguments.
func applyPageGroup(args map[string]any, group any) error {
	object := objectOf(group)
	pageGroupID, _ := object["page_group_id"].(string)
	if pageGroupID == "" {
		return errors.New("browser.page-group.resolve returned no page group")
	}
	args["_xsec_page_group_id"] = pageGroupID
	useExisting, _ := object["use_existing_page"].(bool)
	args["_xsec_use_existing_page"] = useExisting
	if args["page_id"] == nil {
		if current, ok := object["current_page_id"].(string); ok && current != "" {
			args["_xsec_page_id"] = current
		}
	} else {
		args["_xsec_page_id"] = args["page_id"]
	}
	return nil
}

func isDocumentTool(tool string) bool {
	return tool == "browser_take_screenshot" || tool == "browser_pdf_save"
}

func documentDataKey(tool string) string {
	if tool == "browser_pdf_save" {
		return "pdf_b64"
	}
	return "screenshot_b64"
}

// resultPayload is the bridge result's payload, unwrapping the page-group wrapper when present.
func resultPayload(result any) any {
	if object, ok := result.(map[string]any); ok {
		if wrapped, present := object["_xsec_wrapped_value"]; present {
			return wrapped
		}
	}
	return result
}

// resultPayloadMut returns the payload object that document results are written into.
func resultPayloadMut(result any) (map[string]any, error) {
	object, ok := result.(map[string]any)
	if !ok {
		return nil, errors.New("browser document result must be an object")
	}
	if wrapped, present := object["_xsec_wrapped_value"]; present {
		payload, ok := wrapped.(map[string]any)
		if !ok {
			return nil, errors.New("browser document result must be an object")
		}
		return payload, nil
	}
	return object, nil
}

// enforceDocumentSize refuses a document larger than the 16 MiB ceiling.
func enforceDocumentSize(tool string, result any) error {
	encoded, ok := objectOf(resultPayload(result))[documentDataKey(tool)].(string)
	if !ok {
		return nil
	}
	decoded, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return fmt.Errorf("decode browser document: %w", err)
	}
	if len(decoded) > maxDocumentBytes {
		return errors.New("browser document exceeds 16 MiB")
	}
	return nil
}

// saveDocument stores a document result as evidence, through the Host when hosted and on disk when standalone.
func (s *Server) saveDocument(ctx context.Context, handle, tool string, args map[string]any, result any) error {
	encoded, ok := objectOf(resultPayload(result))[documentDataKey(tool)].(string)
	if !ok {
		return errors.New("browser document data was omitted before evidence persistence")
	}
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return fmt.Errorf("decode browser evidence document: %w", err)
	}
	filename, err := evidenceFilename(tool, args)
	if err != nil {
		return err
	}
	contentType := "image/png"
	if tool == "browser_pdf_save" {
		contentType = "application/pdf"
	}
	var evidence any
	if s.cfg.Mode.IsHosted() {
		evidence, err = s.saveHostedEvidence(ctx, handle, args, filename, contentType, data)
	} else {
		evidence, err = saveStandaloneEvidence(s.cfg.EvidenceRoot, filename, contentType, data)
	}
	if err != nil {
		return err
	}
	payload, err := resultPayloadMut(result)
	if err != nil {
		return err
	}
	payload["evidence"] = evidence
	return nil
}

// saveHostedEvidence runs the Host's begin, write, and commit sequence for one document.
func (s *Server) saveHostedEvidence(ctx context.Context, handle string, args map[string]any, filename, contentType string, data []byte) (any, error) {
	begun, err := s.cfg.Mode.Call(detached(ctx), handle, "browser.evidence.begin", map[string]any{
		"browser_session_id": args["browser_session_id"],
		"filename":           filename,
		"content_type":       contentType,
		"size_bytes":         len(data),
		"finding_id":         args["finding_id"],
	})
	if err != nil {
		return nil, err
	}
	evidenceID, ok := objectOf(begun)["evidence_id"].(string)
	if !ok {
		return nil, errors.New("browser.evidence.begin returned no evidence_id")
	}
	chunkSize, err := evidenceChunkSize(begun)
	if err != nil {
		return nil, err
	}
	for offset := 0; offset < len(data); offset += chunkSize {
		end := min(offset+chunkSize, len(data))
		if _, err := s.cfg.Mode.Call(detached(ctx), handle, "browser.evidence.write", map[string]any{
			"evidence_id":    evidenceID,
			"offset":         offset,
			"content_base64": base64.StdEncoding.EncodeToString(data[offset:end]),
		}); err != nil {
			return nil, err
		}
	}
	return s.cfg.Mode.Call(detached(ctx), handle, "browser.evidence.commit", map[string]any{"evidence_id": evidenceID})
}

// evidenceChunkSize 取 Host 在 begin 里声明的单次写入上限；缺失或非正数时失败，不猜一个值。
func evidenceChunkSize(begun any) (int, error) {
	n, ok := objectOf(begun)["max_chunk_bytes"].(json.Number)
	if !ok {
		return 0, errors.New("browser.evidence.begin returned no max_chunk_bytes")
	}
	size, err := n.Int64()
	if err != nil || size <= 0 {
		return 0, errors.New("browser.evidence.begin returned an invalid max_chunk_bytes")
	}
	return int(size), nil
}

// saveStandaloneEvidence writes one document into a fresh directory under the evidence root.
func saveStandaloneEvidence(root, filename, contentType string, data []byte) (map[string]any, error) {
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil, fmt.Errorf("canonicalize standalone evidence root: %w", err)
	}
	evidenceID := "evidence-" + newUUID()
	directory := filepath.Join(realRoot, evidenceID)
	if err := os.Mkdir(directory, 0o700); err != nil {
		return nil, fmt.Errorf("create standalone evidence directory: %w", err)
	}
	path := filepath.Join(directory, filename)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return nil, fmt.Errorf("write standalone evidence: %w", err)
	}
	sum := sha256.Sum256(data)
	return map[string]any{
		"evidence_id":  evidenceID,
		"path":         path,
		"content_type": contentType,
		"size_bytes":   len(data),
		"sha256":       hex.EncodeToString(sum[:]),
	}, nil
}

// evidenceFilename is the caller's filename or the tool's default. A name must be a single path component.
func evidenceFilename(tool string, args map[string]any) (string, error) {
	filename := "screenshot.png"
	if tool == "browser_pdf_save" {
		filename = "page.pdf"
	}
	if requested, ok := args["evidence_filename"].(string); ok {
		filename = requested
	}
	if filename == "" || filename == "." || filename == ".." ||
		strings.ContainsAny(filename, "/\\\x00") || filepath.Base(filename) != filename {
		return "", errors.New("invalid evidence filename")
	}
	return filename, nil
}

// stripRoutingMetadata removes the page-group routing keys from a result before it goes to the caller.
func stripRoutingMetadata(result any) any {
	object, ok := result.(map[string]any)
	if !ok {
		return result
	}
	wrapped, hasWrapped := object["_xsec_wrapped_value"]
	delete(object, "_xsec_wrapped_value")
	delete(object, "_xsec_page_group_id")
	delete(object, "_xsec_page_id")
	if hasWrapped {
		return wrapped
	}
	return object
}

// observedPageID is the page a result says it acted on. browser_tabs also reports its current page.
func observedPageID(tool string, result any) (string, bool) {
	object, ok := result.(map[string]any)
	if !ok {
		return "", false
	}
	if page, ok := object["_xsec_page_id"].(string); ok {
		return page, true
	}
	if tool == "browser_tabs" {
		if page, ok := object["current_page_id"].(string); ok {
			return page, true
		}
	}
	return "", false
}
