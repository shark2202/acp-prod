package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path"
	"sort"
	"strconv"
	"strings"

	"acpprod/internal/ports"
)

// ConfigReader is the bounded configuration inventory/status surface. The
// runtime satisfies it; nil degrades closed with 501.
type ConfigReader interface {
	ConfigInventory(ctx context.Context) (map[string]any, error)
	ConfigStatus(ctx context.Context) (map[string]any, error)
	ConfigExport(ctx context.Context) (map[string]any, error)
}

// ConfigWriter is the config validate/apply/rollback/resolve surface. Documents
// are raw config text (never resolved secrets); the runtime validates them with
// the same schema/reconciler path the file provider uses. nil degrades closed
// with 501.
type ConfigWriter interface {
	ConfigValidate(ctx context.Context, files map[string][]byte, mode string) (map[string]any, error)
	ConfigApply(ctx context.Context, files map[string][]byte, mode string, dryRun bool) (map[string]any, error)
	ConfigApplyIf(ctx context.Context, files map[string][]byte, mode string, dryRun bool, expectedGeneration *uint64) (map[string]any, error)
	ConfigRollback(ctx context.Context, toGeneration *uint64) (map[string]any, error)
	ConfigResolve(ctx context.Context, key, strategy string) (map[string]any, error)
}

func (s *Server) handleConfigInventory(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	if err := s.authorize(r, "config:read", ports.ResourceRef{WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID, Kind: "config"}); err != nil {
		writeProblem(w, r, err)
		return
	}
	if s.deps.Config == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	out, err := s.deps.Config.ConfigInventory(r.Context())
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleConfigStatus(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	if err := s.authorize(r, "config:read", ports.ResourceRef{WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID, Kind: "config"}); err != nil {
		writeProblem(w, r, err)
		return
	}
	if s.deps.Config == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	out, err := s.deps.Config.ConfigStatus(r.Context())
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleConfigExport(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	if err := s.authorize(r, "config:read", ports.ResourceRef{WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID, Kind: "config"}); err != nil {
		writeProblem(w, r, err)
		return
	}
	if s.deps.Config == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	out, err := s.deps.Config.ConfigExport(r.Context())
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	s.recordConfigAudit(r, "config.export", map[string]any{
		"operator":           auditActor(r),
		"source_environment": p.EnvironmentID,
		"target_environment": "",
		"diff":               configExportDiff(out),
	})
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleConfigValidate(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	if err := s.authorize(r, "config:read", ports.ResourceRef{WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID, Kind: "config"}); err != nil {
		writeProblem(w, r, err)
		return
	}
	if s.deps.ConfigWriter == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	req, err := decodeConfigBundle(r, false)
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	out, err := s.deps.ConfigWriter.ConfigValidate(r.Context(), req.files, req.mode)
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleConfigApply(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	// Applying a bundle mutates the authoritative config media; reads use
	// config:read, so the write path requires config:write (admin:* covers both).
	if err := s.authorize(r, "config:write", ports.ResourceRef{WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID, Kind: "config"}); err != nil {
		writeProblem(w, r, err)
		return
	}
	if s.deps.ConfigWriter == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	sourceEnvironment, err := configSourceEnvironment(r)
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	req, err := decodeConfigBundle(r, true)
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	out, err := s.deps.ConfigWriter.ConfigApplyIf(r.Context(), req.files, req.mode, req.dryRun, req.expected)
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	// FR-ENV4: every apply (including a dry-run preview) leaves a structured
	// config audit event beside the generic middleware row.
	s.recordConfigAudit(r, "config.apply", map[string]any{
		"operator":           auditActor(r),
		"source_environment": sourceEnvironment,
		"target_environment": p.EnvironmentID,
		"diff":               configApplyDiff(out),
	})
	writeJSON(w, http.StatusOK, out)
}

// configSourceEnvironment validates the optional promotion source header. An
// absent or blank header means "unknown source": it is recorded as empty and
// never guessed from other request state.
func configSourceEnvironment(r *http.Request) (string, error) {
	value := strings.TrimSpace(r.Header.Get("X-ACP-Source-Environment"))
	if value == "" {
		return "", nil
	}
	if !validAuditEnvironment(value) {
		return "", validationFailed(
			"X-ACP-Source-Environment must be a simple environment id", "/source_environment")
	}
	return value, nil
}

// validAuditEnvironment bounds the header to a conservative id alphabet so a
// free-form policy string cannot smuggle control characters into the detail.
func validAuditEnvironment(value string) bool {
	if value == "" || len(value) > 128 {
		return false
	}
	for i := 0; i < len(value); i++ {
		c := value[i]
		alnum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		if i == 0 {
			if !alnum {
				return false
			}
			continue
		}
		if !alnum && c != '.' && c != '_' && c != '-' && c != ':' {
			return false
		}
	}
	return true
}

// configExportDiff summarizes an export without exposing document bodies:
// a sorted canonical digest over (path, sha256(content)) plus the file count.
func configExportDiff(out map[string]any) map[string]any {
	files, _ := out["files"].(map[string]string)
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	digest := sha256.New()
	for _, name := range names {
		_, _ = digest.Write([]byte(name))
		_, _ = digest.Write([]byte{0})
		sum := sha256.Sum256([]byte(files[name]))
		_, _ = digest.Write(sum[:])
	}
	return map[string]any{
		"file_count": len(files),
		"sha256":     hex.EncodeToString(digest.Sum(nil)),
	}
}

// configApplyDiff derives the audit diff from the apply response. Only file
// paths/counts and generation metadata are kept; file contents never enter the
// audit row.
func configApplyDiff(out map[string]any) map[string]any {
	added, updated, removed := []string{}, []string{}, []string{}
	if changes, ok := out["changes"].(map[string]any); ok {
		added = auditStringList(changes["added"])
		updated = auditStringList(changes["updated"])
		removed = auditStringList(changes["removed"])
	}
	files := auditStringList(out["files"])
	diff := map[string]any{
		"file_count": len(files),
		"files":      files,
		"added":      added,
		"updated":    updated,
		"removed":    removed,
	}
	for _, key := range []string{"generation", "mode", "changed", "would_change", "dry_run"} {
		if value, ok := out[key]; ok {
			diff[key] = value
		}
	}
	return diff
}

func auditStringList(value any) []string {
	switch typed := value.(type) {
	case []string:
		return typed
	case []any:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			if text, ok := item.(string); ok {
				out = append(out, text)
			}
		}
		return out
	}
	return []string{}
}

// handleConfigRollback restores a recorded generation. It is a config write:
// rollback rewrites the authoritative media and re-projects it.
func (s *Server) handleConfigRollback(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	if err := s.authorize(r, "config:write", ports.ResourceRef{WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID, Kind: "config"}); err != nil {
		writeProblem(w, r, err)
		return
	}
	if s.deps.ConfigWriter == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	toGeneration, err := decodeConfigRollback(r)
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	out, err := s.deps.ConfigWriter.ConfigRollback(r.Context(), toGeneration)
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// handleConfigResolve settles one preserved file/API conflict. It is a config
// write: take_file rewrites the authoritative media and re-projects it, while
// take_api keeps the committed store state (with best-effort writeback when the
// provider advertises it).
func (s *Server) handleConfigResolve(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	if err := s.authorize(r, "config:write", ports.ResourceRef{WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID, Kind: "config"}); err != nil {
		writeProblem(w, r, err)
		return
	}
	if s.deps.ConfigWriter == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	key, strategy, err := decodeConfigResolve(r)
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	out, err := s.deps.ConfigWriter.ConfigResolve(r.Context(), key, strategy)
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// decodeConfigResolve parses {key, strategy}. Both fields are required; an
// unknown strategy is a 422 with a pointer rather than a silent default.
func decodeConfigResolve(r *http.Request) (string, string, error) {
	var body struct {
		Key      json.RawMessage `json:"key"`
		Strategy json.RawMessage `json:"strategy"`
	}
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	if err := dec.Decode(&body); err != nil {
		return "", "", invalidRequest("invalid JSON body")
	}
	if body.Key == nil {
		return "", "", validationFailed("key is required", "/key")
	}
	var key string
	if err := json.Unmarshal(body.Key, &key); err != nil || key == "" {
		return "", "", validationFailed("key must be a non-empty string", "/key")
	}
	if body.Strategy == nil {
		return "", "", validationFailed("strategy is required", "/strategy")
	}
	var strategy string
	if err := json.Unmarshal(body.Strategy, &strategy); err != nil {
		return "", "", validationFailed("strategy must be a string", "/strategy")
	}
	switch strategy {
	case "take_file", "take_api":
	default:
		return "", "", validationFailed("strategy must be take_file or take_api", "/strategy")
	}
	return key, strategy, nil
}

// decodeConfigRollback accepts an optional {to_generation} body. An absent,
// empty or null body means "the previous committed generation".
func decodeConfigRollback(r *http.Request) (*uint64, error) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		return nil, invalidRequest("invalid JSON body")
	}
	trimmed := string(bytes.TrimSpace(raw))
	if trimmed == "" || trimmed == "null" {
		return nil, nil
	}
	var body struct {
		ToGeneration json.RawMessage `json:"to_generation"`
	}
	if err := json.Unmarshal([]byte(trimmed), &body); err != nil {
		return nil, invalidRequest("invalid JSON body")
	}
	if body.ToGeneration == nil || string(bytes.TrimSpace(body.ToGeneration)) == "null" {
		return nil, nil
	}
	var generation uint64
	if err := json.Unmarshal(body.ToGeneration, &generation); err != nil {
		return nil, validationFailed("to_generation must be a non-negative integer", "/to_generation")
	}
	return &generation, nil
}

type configBundleRequest struct {
	files    map[string][]byte
	mode     string
	dryRun   bool
	expected *uint64
}

// decodeConfigBundle parses {files, mode?, dry_run?, expected_generation?}
// strictly enough to reject a malformed bundle before it reaches the runtime.
// Documents are strings of raw config text; secret values are never accepted or
// resolved here. An optional If-Match header carries the same optimistic-write
// generation; both surfaces must agree when both are present.
func decodeConfigBundle(r *http.Request, allowDryRun bool) (configBundleRequest, error) {
	var body struct {
		Files              json.RawMessage `json:"files"`
		Mode               json.RawMessage `json:"mode"`
		DryRun             json.RawMessage `json:"dry_run"`
		ExpectedGeneration json.RawMessage `json:"expected_generation"`
	}
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	if err := dec.Decode(&body); err != nil {
		return configBundleRequest{}, invalidRequest("invalid JSON body")
	}
	if body.Files == nil {
		return configBundleRequest{}, validationFailed("files is required", "/files")
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(body.Files, &raw); err != nil {
		return configBundleRequest{}, validationFailed("files must be an object", "/files")
	}
	if len(raw) == 0 {
		return configBundleRequest{}, validationFailed("files must be a non-empty object", "/files")
	}
	out := configBundleRequest{files: make(map[string][]byte, len(raw))}
	for name, val := range raw {
		if err := validateConfigDocumentPath(name); err != nil {
			return configBundleRequest{}, validationFailed(err.Error(), "/files/"+escapeJSONPointer(name))
		}
		var text string
		if err := json.Unmarshal(val, &text); err != nil {
			return configBundleRequest{}, validationFailed("file value must be a string", "/files/"+escapeJSONPointer(name))
		}
		out.files[name] = []byte(text)
	}
	if body.Mode != nil {
		var mode string
		if err := json.Unmarshal(body.Mode, &mode); err != nil {
			return configBundleRequest{}, validationFailed("mode must be a string", "/mode")
		}
		out.mode = mode
	}
	if allowDryRun && body.DryRun != nil {
		var dryRun bool
		if err := json.Unmarshal(body.DryRun, &dryRun); err != nil {
			return configBundleRequest{}, validationFailed("dry_run must be a boolean", "/dry_run")
		}
		out.dryRun = dryRun
	}
	if body.ExpectedGeneration != nil {
		var generation uint64
		_ = json.Unmarshal(body.ExpectedGeneration, &generation)
		out.expected = &generation
	}
	if header := strings.TrimSpace(r.Header.Get("If-Match")); header != "" {
		headerGeneration, err := parseIfMatchGeneration(header)
		if err != nil {
			return configBundleRequest{}, validationFailed(err.Error(), "/expected_generation")
		}
		if out.expected != nil && *out.expected != headerGeneration {
			return configBundleRequest{}, validationFailed("expected_generation and If-Match disagree", "/expected_generation")
		}
		out.expected = &headerGeneration
	}
	return out, nil
}

// parseIfMatchGeneration accepts the generation forms this API emits: a bare
// decimal, "N", or W/"N". It intentionally rejects "*" and lists, because a
// wildcard would turn an optimistic write into an unconditional one.
func parseIfMatchGeneration(raw string) (uint64, error) {
	value := strings.TrimSpace(raw)
	if strings.HasPrefix(value, "W/") {
		value = strings.TrimSpace(strings.TrimPrefix(value, "W/"))
	}
	if len(value) >= 2 && value[0] == '"' && value[len(value)-1] == '"' {
		value = value[1 : len(value)-1]
	}
	if value == "" || value == "*" {
		return 0, errors.New("If-Match must name one generation")
	}
	generation, err := strconv.ParseUint(value, 10, 64)
	if err != nil {
		return 0, errors.New("If-Match must be a non-negative generation number")
	}
	return generation, nil
}

// validateConfigDocumentPath requires a relative slash-separated *.json path
// with no empty, dot, traversal or hidden segments. Anything else is rejected
// with a JSON Pointer rather than being silently ignored by the file provider.
func validateConfigDocumentPath(name string) error {
	if name == "" {
		return errors.New("file path must be non-empty")
	}
	if strings.HasPrefix(name, "/") {
		return errors.New("file path must be relative")
	}
	if strings.Contains(name, "\\") {
		return errors.New("file path must not contain backslashes")
	}
	if path.Clean(name) != name {
		return errors.New("file path must not contain empty, . or .. segments")
	}
	if !strings.HasSuffix(name, ".json") {
		return errors.New("file path must be a .json document")
	}
	for _, seg := range strings.Split(name, "/") {
		if seg == "" || seg == "." || seg == ".." || strings.HasPrefix(seg, ".") {
			return errors.New("file path must not contain empty, . or .. segments")
		}
	}
	return nil
}

func escapeJSONPointer(s string) string {
	s = strings.ReplaceAll(s, "~", "~0")
	return strings.ReplaceAll(s, "/", "~1")
}
