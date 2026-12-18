package genui

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"acpprod/internal/ports"
)

// AppRef identifies an MCP App resource attached to a tool result.
type AppRef struct {
	AppID       string `json:"app_id"`
	Version     string `json:"version"`
	ResourceURI string `json:"resource_uri"`
	MimeType    string `json:"mime_type"`
	Signature   string `json:"signature,omitempty"`
}

// Result is one registered tool-call result envelope.
type Result struct {
	CallID        string         `json:"call_id"`
	ResultVersion int64          `json:"result_version"`
	Structured    map[string]any `json:"structured,omitempty"`
	SafeText      string         `json:"safe_text,omitempty"`
	AppRef        *AppRef        `json:"app_ref,omitempty"`
}

const (
	maxStructuredBytes = 32768
	maxSafeTextBytes   = 8192
	maxAppHTMLBytes    = 65536
)

// PutResult registers a tool result envelope for a call. Later versions replace
// the previous envelope; tickets bound to an older version stop matching.
func (s *Service) PutResult(ctx context.Context, p ports.Principal, callID string, body map[string]any) (map[string]any, error) {
	if callID == "" {
		return nil, validationFailed("call_id is required", "/call_id")
	}
	if s.authz != nil {
		if err := s.authz.Authorize(ctx, p, ports.Action{Name: "genui:write"},
			ports.ResourceRef{WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID, Kind: "result", Key: callID}); err != nil {
			return nil, err
		}
	}
	res := Result{CallID: callID}
	if v, ok := asInt(body["result_version"]); ok && v > 0 {
		res.ResultVersion = v
	}
	if st, ok := body["structured"].(map[string]any); ok {
		raw, _ := json.Marshal(st)
		if len(raw) > maxStructuredBytes {
			return nil, validationFailed("structured result exceeds size limit", "/structured")
		}
		res.Structured = st
	}
	if txt, ok := body["safe_text"].(string); ok {
		if len(txt) > maxSafeTextBytes {
			return nil, validationFailed("safe_text exceeds size limit", "/safe_text")
		}
		res.SafeText = txt
	}
	if raw, ok := body["app_ref"].(map[string]any); ok {
		ref := &AppRef{}
		ref.AppID, _ = raw["app_id"].(string)
		ref.Version, _ = raw["version"].(string)
		ref.ResourceURI, _ = raw["resource_uri"].(string)
		ref.MimeType, _ = raw["mime_type"].(string)
		ref.Signature, _ = raw["signature"].(string)
		if ref.AppID == "" || ref.Version == "" {
			return nil, validationFailed("app_ref requires app_id and version", "/app_ref")
		}
		res.AppRef = ref
	}
	appHTML, _ := body["app_html"].(string)
	if len(appHTML) > maxAppHTMLBytes {
		return nil, validationFailed("app_html exceeds size limit", "/app_html")
	}
	if appHTML != "" && res.AppRef == nil {
		return nil, validationFailed("app_html requires app_ref", "/app_html")
	}
	now := s.now()
	var structuredJSON, appRefJSON any
	if res.Structured != nil {
		raw, _ := json.Marshal(res.Structured)
		structuredJSON = string(raw)
	}
	if res.AppRef != nil {
		raw, _ := json.Marshal(res.AppRef)
		appRefJSON = string(raw)
	}
	err := s.db.Do(ctx, func(tx *sql.Tx) error {
		if res.ResultVersion == 0 {
			var cur int64
			err := tx.QueryRowContext(ctx, `
				SELECT result_version FROM genui_result WHERE workspace_id=? AND environment_id=? AND call_id=?`,
				p.WorkspaceID, p.EnvironmentID, callID).Scan(&cur)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			res.ResultVersion = cur + 1
		}
		_, err := tx.ExecContext(ctx, `
			INSERT INTO genui_result(workspace_id, environment_id, call_id, result_version, structured_json, safe_text, app_ref_json, app_html, created_at)
			VALUES (?,?,?,?,?,?,?,?,?)
			ON CONFLICT(workspace_id, environment_id, call_id) DO UPDATE SET
			  result_version=excluded.result_version, structured_json=excluded.structured_json,
			  safe_text=excluded.safe_text, app_ref_json=excluded.app_ref_json, app_html=excluded.app_html, created_at=excluded.created_at`,
			p.WorkspaceID, p.EnvironmentID, callID, res.ResultVersion, structuredJSON, res.SafeText, appRefJSON, nullableString(appHTML), nowRFC(now))
		return err
	})
	if err != nil {
		return nil, err
	}
	s.audit(ctx, p.WorkspaceID, p.EnvironmentID, PrincipalKey(p), "genui.result.put", res.CallID,
		fmt.Sprintf("version=%d", res.ResultVersion), nil)
	out := map[string]any{"call_id": res.CallID, "result_version": res.ResultVersion}
	if res.Structured != nil {
		out["structured"] = res.Structured
	}
	if res.SafeText != "" {
		out["safe_text"] = res.SafeText
	}
	if res.AppRef != nil {
		out["app_ref"] = res.AppRef
	}
	if appHTML != "" {
		out["app_available"] = true
	}
	return out, nil
}

func nullableString(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// GetResult reads one registered result envelope within the caller's scope.
func (s *Service) GetResult(ctx context.Context, env ports.EnvScope, callID string) (map[string]any, error) {
	if callID == "" {
		return nil, validationFailed("call_id is required", "/id")
	}
	var (
		version    int64
		structured sql.NullString
		safeText   sql.NullString
		appRef     sql.NullString
		createdAt  string
	)
	err := s.db.QueryRowContext(ctx, `
		SELECT result_version, structured_json, safe_text, app_ref_json, created_at
		  FROM genui_result WHERE workspace_id=? AND environment_id=? AND call_id=?`,
		env.WorkspaceID, env.EnvironmentID, callID).Scan(&version, &structured, &safeText, &appRef, &createdAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, &ports.Error{Code: "not_found", Message: "result " + callID, HTTPStatus: 404}
	}
	if err != nil {
		return nil, err
	}
	out := map[string]any{"call_id": callID, "result_version": version, "created_at": createdAt}
	if structured.Valid {
		var st map[string]any
		if json.Unmarshal([]byte(structured.String), &st) == nil {
			out["structured"] = st
		}
	}
	if safeText.Valid && safeText.String != "" {
		out["safe_text"] = safeText.String
	}
	if appRef.Valid {
		var ref AppRef
		if json.Unmarshal([]byte(appRef.String), &ref) == nil {
			out["app_ref"] = ref
		}
	}
	return out, nil
}

// lookupResultVersion returns the stored version for a call, or 0 when absent.
func (s *Service) lookupResultVersion(ctx context.Context, ws, eid, callID string) (int64, bool, error) {
	var v int64
	err := s.db.QueryRowContext(ctx, `
		SELECT result_version FROM genui_result WHERE workspace_id=? AND environment_id=? AND call_id=?`,
		ws, eid, callID).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	return v, true, nil
}

// readResultTx re-reads a stored result inside a transaction (handoff redeem).
func (s *Service) readResultTx(ctx context.Context, tx *sql.Tx, ws, eid, callID string) (map[string]any, error) {
	var (
		version    int64
		structured sql.NullString
		safeText   sql.NullString
		appRef     sql.NullString
	)
	err := tx.QueryRowContext(ctx, `
		SELECT result_version, structured_json, safe_text, app_ref_json
		  FROM genui_result WHERE workspace_id=? AND environment_id=? AND call_id=?`,
		ws, eid, callID).Scan(&version, &structured, &safeText, &appRef)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, &ports.Error{Code: "not_found", Message: "result " + callID, HTTPStatus: 404}
	}
	if err != nil {
		return nil, err
	}
	out := map[string]any{"call_id": callID, "result_version": version}
	if structured.Valid {
		var st map[string]any
		if json.Unmarshal([]byte(structured.String), &st) == nil {
			out["structured"] = st
		}
	}
	if safeText.Valid && safeText.String != "" {
		out["safe_text"] = safeText.String
	}
	if appRef.Valid {
		var ref AppRef
		if json.Unmarshal([]byte(appRef.String), &ref) == nil {
			out["app_ref"] = ref
		}
	}
	return out, nil
}

func jsonUnmarshal(raw string, v any) error {
	return json.Unmarshal([]byte(raw), v)
}
