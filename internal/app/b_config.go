package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"acpprod/internal/ports"
)

// bConfigItems is the {version, items:[{key,name,spec}]} envelope shared by
// senders.json / channels.json / bindings.json (contracts/config-bundle.schema.json).
type bConfigItems struct {
	Items []struct {
		Key  string         `json:"key"`
		Name string         `json:"name"`
		Spec map[string]any `json:"spec"`
	} `json:"items"`
}

func (r *Runtime) applySendersFile(ctx context.Context, name string, raw []byte) error {
	if r.Sender == nil {
		return nil
	}
	var f bConfigItems
	if err := json.Unmarshal(raw, &f); err != nil {
		return fmt.Errorf("app: parse %s: %w", name, err)
	}
	for _, it := range f.Items {
		body := make(map[string]any, len(it.Spec)+4)
		for k, v := range it.Spec {
			body[k] = v
		}
		body["key"] = it.Key
		if it.Name != "" {
			body["name"] = it.Name
		}
		// The sender transport spec is the file item's spec; UpsertSender reads
		// type/daily_limit from the body and from_email/url from spec.
		body["spec"] = it.Spec
		if _, err := r.Sender.UpsertSender(ctx, r.configEnv, body); err != nil {
			return fmt.Errorf("app: project sender %q: %w", it.Key, err)
		}
	}
	return nil
}

func (r *Runtime) applyChannelsFile(ctx context.Context, name string, raw []byte) error {
	if r.Channel == nil {
		return nil
	}
	var f bConfigItems
	if err := json.Unmarshal(raw, &f); err != nil {
		return fmt.Errorf("app: parse %s: %w", name, err)
	}
	for _, it := range f.Items {
		body := make(map[string]any, len(it.Spec)+2)
		for k, v := range it.Spec {
			body[k] = v
		}
		body["key"] = it.Key
		if it.Name != "" {
			body["name"] = it.Name
		}
		if _, err := r.Channel.CreateChannel(ctx, r.configEnv, body); err != nil {
			if appErrCode(err) == "channel_conflict" {
				continue // already projected: keep apply idempotent
			}
			return fmt.Errorf("app: project channel %q: %w", it.Key, err)
		}
	}
	return nil
}

func (r *Runtime) applyBindingsFile(ctx context.Context, name string, raw []byte) error {
	if r.Channel == nil {
		return nil
	}
	var f bConfigItems
	if err := json.Unmarshal(raw, &f); err != nil {
		return fmt.Errorf("app: parse %s: %w", name, err)
	}
	for _, it := range f.Items {
		body := make(map[string]any, len(it.Spec))
		for k, v := range it.Spec {
			body[k] = v
		}
		if _, err := r.Channel.CreateBinding(ctx, r.configEnv, body); err != nil {
			// A config bundle may declare a binding ahead of session/channel
			// provisioning, and re-applying must be idempotent.
			switch appErrCode(err) {
			case "binding_conflict", "session_not_found", "channel_not_found":
				continue
			}
			return fmt.Errorf("app: project binding (channel=%v session=%v): %w", it.Spec["channel"], it.Spec["session"], err)
		}
	}
	return nil
}

// applyPluginsFile projects plugins.json ({version, plugins:[PluginSpec]}) into
// the plugin table. Install only registers; starting is an admin action.
func (r *Runtime) applyPluginsFile(ctx context.Context, raw []byte) error {
	if r.Plugin == nil {
		return nil
	}
	var f struct {
		Plugins []map[string]any `json:"plugins"`
	}
	if err := json.Unmarshal(raw, &f); err != nil {
		return fmt.Errorf("app: parse plugins.json: %w", err)
	}
	for _, p := range f.Plugins {
		spec := ports.PluginSpec{
			Key:         bstr(p, "key"),
			Kind:        bstr(p, "kind"),
			Integration: bstr(p, "integration"),
			Version:     bstr(p, "version"),
			Entrypoint:  bstrSlice(p["entrypoint"]),
		}
		if spec.Integration == "" {
			spec.Integration = "process"
		}
		cfg := map[string]any{}
		// A notifier/channel process needs its transport config (most visibly
		// env_allow) at spawn time. capabilities is the schema field for that
		// per-plugin config; Install persists it into the capabilities column.
		if caps, ok := p["capabilities"].(map[string]any); ok {
			for k, v := range caps {
				cfg[k] = v
			}
		}
		if mr, ok := p["min_runtime_version"].(string); ok && mr != "" {
			cfg["min_runtime_version"] = mr
		}
		spec.Config = cfg
		if _, err := r.Plugin.Install(ctx, spec); err != nil {
			if appErrCode(err) == "plugin_name_conflict" {
				// A re-applied plugins.json must be able to change an existing
				// notifier's version/entrypoint/config. Channel and builtin
				// rows keep the historical skip (UpdateNotifier rejects them
				// with the same conflict code), so their behavior is unchanged.
				if spec.Kind == "notifier" {
					if _, uerr := r.Plugin.UpdateNotifier(ctx, spec); uerr != nil && appErrCode(uerr) != "plugin_name_conflict" {
						return fmt.Errorf("app: update notifier plugin %q: %w", spec.Key, uerr)
					}
				}
				continue
			}
			return fmt.Errorf("app: project plugin %q: %w", spec.Key, err)
		}
	}
	// A plugins.json projection may have installed a process-form notifier;
	// spawn/register it now so a supervision policy in the same bundle can use
	// it immediately. Discovery is fail-safe and never rejects the projection.
	_ = r.RefreshNotifiers(ctx)
	return nil
}

func appErrCode(err error) string {
	var pe *ports.Error
	if errors.As(err, &pe) {
		return pe.Code
	}
	return ""
}
