package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// acp_prod.json hot_reload bounds (contracts/config-bundle.schema.json
// GlobalConfig). Values outside the documented range are rejected instead of
// silently clamped, so a typo cannot change the watch cadence unnoticed.
const (
	hotReloadDebounceMinMS  = 50
	hotReloadDebounceMaxMS  = 5000
	hotReloadPollMinSeconds = 1
	hotReloadPollMaxSeconds = 300
)

// GlobalHotReload is the explicitly configured hot_reload section of
// <config_root>/acp_prod.json. Pointer fields keep "absent" distinguishable
// from an explicit false or zero: nil means the operator did not set the field,
// so the next precedence layer (environment, then built-in default) applies.
type GlobalHotReload struct {
	Enabled             *bool
	DebounceMS          *int
	PollIntervalSeconds *int
	Writeback           *string
}

// LoadGlobalHotReload reads <configDir>/acp_prod.json. A missing file (or an
// empty config dir) is not an error and returns the zero value: the process
// keeps its historical defaults. A file that exists must be a JSON object; a
// hot_reload section must be an object and may only contain the schema fields
// with valid types, ranges and the single supported writeback strategy. Any
// violation fails closed so a misconfigured server never starts with a
// different watch policy than the operator asked for.
func LoadGlobalHotReload(configDir string) (GlobalHotReload, error) {
	var out GlobalHotReload
	if configDir == "" {
		return out, nil
	}
	name := filepath.Join(configDir, "acp_prod.json")
	raw, err := os.ReadFile(name)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return out, nil
		}
		return out, fmt.Errorf("read acp_prod.json: %w", err)
	}
	var root map[string]json.RawMessage
	if err := json.Unmarshal(raw, &root); err != nil {
		return out, fmt.Errorf("acp_prod.json must be a JSON object: %w", err)
	}
	sectionRaw, ok := root["hot_reload"]
	if !ok {
		return out, nil
	}
	if isJSONNull(sectionRaw) {
		return out, errors.New("acp_prod.json: hot_reload must be an object, not null")
	}
	var section map[string]json.RawMessage
	if err := json.Unmarshal(sectionRaw, &section); err != nil {
		return out, fmt.Errorf("acp_prod.json: hot_reload must be an object: %w", err)
	}
	for key, value := range section {
		switch key {
		case "enabled":
			enabled, err := decodeHotReloadBool(value)
			if err != nil {
				return out, fmt.Errorf("acp_prod.json: hot_reload.enabled %w", err)
			}
			out.Enabled = &enabled
		case "debounce_ms":
			ms, err := decodeHotReloadInt(value)
			if err != nil {
				return out, fmt.Errorf("acp_prod.json: hot_reload.debounce_ms %w", err)
			}
			if ms < hotReloadDebounceMinMS || ms > hotReloadDebounceMaxMS {
				return out, fmt.Errorf("acp_prod.json: hot_reload.debounce_ms must be in [%d,%d], got %d",
					hotReloadDebounceMinMS, hotReloadDebounceMaxMS, ms)
			}
			n := int(ms)
			out.DebounceMS = &n
		case "poll_interval_seconds":
			seconds, err := decodeHotReloadInt(value)
			if err != nil {
				return out, fmt.Errorf("acp_prod.json: hot_reload.poll_interval_seconds %w", err)
			}
			if seconds < hotReloadPollMinSeconds || seconds > hotReloadPollMaxSeconds {
				return out, fmt.Errorf("acp_prod.json: hot_reload.poll_interval_seconds must be in [%d,%d], got %d",
					hotReloadPollMinSeconds, hotReloadPollMaxSeconds, seconds)
			}
			n := int(seconds)
			out.PollIntervalSeconds = &n
		case "writeback":
			writeback, err := decodeHotReloadString(value)
			if err != nil {
				return out, fmt.Errorf("acp_prod.json: hot_reload.writeback %w", err)
			}
			if writeback != "atomic" {
				return out, fmt.Errorf("acp_prod.json: hot_reload.writeback must be %q, got %q", "atomic", writeback)
			}
			out.Writeback = &writeback
		default:
			return out, fmt.Errorf("acp_prod.json: hot_reload.%s is not a supported field", key)
		}
	}
	return out, nil
}

func isJSONNull(raw json.RawMessage) bool {
	return bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}

func decodeHotReloadBool(raw json.RawMessage) (bool, error) {
	if isJSONNull(raw) {
		return false, errors.New("must be a boolean, not null")
	}
	var v bool
	if err := json.Unmarshal(raw, &v); err != nil {
		return false, errors.New("must be a boolean")
	}
	return v, nil
}

func decodeHotReloadInt(raw json.RawMessage) (int64, error) {
	if isJSONNull(raw) {
		return 0, errors.New("must be an integer, not null")
	}
	var v int64
	if err := json.Unmarshal(raw, &v); err != nil {
		return 0, errors.New("must be an integer")
	}
	return v, nil
}

func decodeHotReloadString(raw json.RawMessage) (string, error) {
	if isJSONNull(raw) {
		return "", errors.New("must be a string, not null")
	}
	var v string
	if err := json.Unmarshal(raw, &v); err != nil {
		return "", errors.New("must be a string")
	}
	return v, nil
}
