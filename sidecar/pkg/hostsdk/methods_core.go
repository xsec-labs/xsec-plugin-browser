package hostsdk

import (
	"context"
	"encoding/json"
)

// HostContext is the unified identity metadata returned by host.context.resolve.
type HostContext struct {
	PluginID        string   `json:"pluginId"`
	ProjectID       string   `json:"projectId,omitempty"`
	SessionID       string   `json:"sessionId,omitempty"`
	AssignmentID    string   `json:"assignmentId,omitempty"`
	LeaseGeneration int64    `json:"leaseGeneration,omitempty"`
	Role            string   `json:"role,omitempty"`
	SubagentID      string   `json:"subagentId,omitempty"`
	NodeID          string   `json:"nodeId,omitempty"`
	Scopes          []string `json:"scopes,omitempty"`
	AllowedTools    []string `json:"allowedTools,omitempty"`
	ArtifactSHA256  string   `json:"artifactSha256,omitempty"`
	CapabilityHash  string   `json:"capabilityHash,omitempty"`
}

// ContextResolve resolves caller identity and binding metadata via host.context.resolve.
func (c *Client) ContextResolve(ctx context.Context, token, tool string) (HostContext, error) {
	var out HostContext
	params := map[string]any{}
	if tool != "" {
		params["tool"] = tool
	}
	err := c.callInto(ctx, c.resolveToken(token), "host.context.resolve", params, &out)
	return out, err
}

// ConfigValue is returned by host.config.get.
type ConfigValue struct {
	Key   string          `json:"key"`
	Found bool            `json:"found"`
	Value json.RawMessage `json:"value,omitempty"`
}

// ConfigGet reads a single plugin configuration key via host.config.get.
func (c *Client) ConfigGet(ctx context.Context, key string) (ConfigValue, error) {
	var out ConfigValue
	err := c.callInto(ctx, c.token, "host.config.get", map[string]any{"key": key}, &out)
	return out, err
}

// ConfigGetMany reads multiple plugin configuration keys via host.config.getMany.
func (c *Client) ConfigGetMany(ctx context.Context, keys []string) (map[string]json.RawMessage, error) {
	var out struct {
		Values map[string]json.RawMessage `json:"values"`
	}
	err := c.callInto(ctx, c.token, "host.config.getMany", map[string]any{"keys": keys}, &out)
	return out.Values, err
}

// ConfigSet writes a single plugin configuration key via host.config.set.
func (c *Client) ConfigSet(ctx context.Context, key string, value any) error {
	_, err := c.Call(ctx, "host.config.set", map[string]any{"key": key, "value": value})
	return err
}

// SecretSlotStatus reports whether one plugin credential slot is configured in the host vault.
type SecretSlotStatus struct {
	Slot       string `json:"slot"`
	Configured bool   `json:"configured"`
	UpdatedAt  string `json:"updatedAt,omitempty"`
}

// SecretsStatus checks configuration state of plugin secret slots via host.secrets.status.
func (c *Client) SecretsStatus(ctx context.Context, slots []string) ([]SecretSlotStatus, error) {
	var out struct {
		Slots []SecretSlotStatus `json:"slots"`
	}
	err := c.callInto(ctx, c.token, "host.secrets.status", map[string]any{"slots": slots}, &out)
	return out.Slots, err
}

// ProjectAssetsImportRequest imports discovered assets into the bound project.
type ProjectAssetsImportRequest struct {
	Token     string           `json:"-"`
	ProjectID string           `json:"projectId,omitempty"`
	Source    string           `json:"source,omitempty"`
	Assets    []map[string]any `json:"assets"`
}

// ProjectAssetsImportResult summarizes the project asset import outcome.
type ProjectAssetsImportResult struct {
	Imported int `json:"imported"`
	Updated  int `json:"updated"`
	Skipped  int `json:"skipped"`
}

// ProjectAssetsImport imports assets into the project via host.project.assets.import.
func (c *Client) ProjectAssetsImport(ctx context.Context, req ProjectAssetsImportRequest) (ProjectAssetsImportResult, error) {
	var out ProjectAssetsImportResult
	err := c.callInto(ctx, c.resolveToken(req.Token), "host.project.assets.import", req, &out)
	return out, err
}

// EvidenceCreateRequest creates an evidence record in the bound project.
type EvidenceCreateRequest struct {
	Token       string         `json:"-"`
	ProjectID   string         `json:"projectId,omitempty"`
	Title       string         `json:"title"`
	Kind        string         `json:"kind"`
	ContentType string         `json:"contentType,omitempty"`
	Content     string         `json:"content,omitempty"`
	Metadata    map[string]any `json:"metadata,omitempty"`
}

// EvidenceRecord represents a created host evidence record.
type EvidenceRecord struct {
	ID        string `json:"id"`
	ProjectID string `json:"projectId,omitempty"`
	Title     string `json:"title,omitempty"`
	Kind      string `json:"kind,omitempty"`
	SHA256    string `json:"sha256,omitempty"`
}

// EvidenceCreate creates a project evidence record via host.project.evidence.create.
func (c *Client) EvidenceCreate(ctx context.Context, req EvidenceCreateRequest) (EvidenceRecord, error) {
	var out EvidenceRecord
	err := c.callInto(ctx, c.resolveToken(req.Token), "host.project.evidence.create", req, &out)
	return out, err
}

// OutcomesUpsertRequest upserts structured project outcomes/findings.
type OutcomesUpsertRequest struct {
	Token     string           `json:"-"`
	ProjectID string           `json:"projectId,omitempty"`
	Kind      string           `json:"kind"`
	Items     []map[string]any `json:"items"`
}

// OutcomesUpsertResult reports the upserted outcome IDs.
type OutcomesUpsertResult struct {
	Upserted int      `json:"upserted"`
	IDs      []string `json:"ids,omitempty"`
}

// OutcomesUpsert publishes structured outcomes via host.project.outcomes.upsert.
func (c *Client) OutcomesUpsert(ctx context.Context, req OutcomesUpsertRequest) (OutcomesUpsertResult, error) {
	var out OutcomesUpsertResult
	err := c.callInto(ctx, c.resolveToken(req.Token), "host.project.outcomes.upsert", req, &out)
	return out, err
}
