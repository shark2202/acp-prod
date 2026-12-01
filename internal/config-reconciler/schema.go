package config

import (
	"context"
	"encoding/json"

	"acpprod/internal/ports"
)

// Registry is the v1 SchemaRegistry: it enforces the minimal document shape
// (kind/key required strings, spec an object when present). Cross-document
// reference resolution is done by the Reconciler over the whole candidate
// snapshot, so a dangling reference rejects the entire apply (C2) rather than a
// partial one.
type Registry struct{}

func NewSchemaRegistry() *Registry { return &Registry{} }

// Validate parses raw as one strict JSON object and checks the minimal required
// fields. On failure it returns the Document with Pointers set and an error that
// matches ports.ErrRejected (422).
func (r *Registry) Validate(ctx context.Context, kind string, raw []byte) (ports.Document, error) {
	if err := ctx.Err(); err != nil {
		return ports.Document{}, err
	}
	doc := ports.Document{Kind: kind, Raw: raw}

	var v map[string]any
	if err := json.Unmarshal(raw, &v); err != nil {
		return schemaRejected(doc, "invalid JSON: "+err.Error(), "")
	}
	if v == nil {
		return schemaRejected(doc, "document must be a JSON object", "")
	}
	doc.Value = v

	if kv, present := v["kind"]; present {
		k, ok := kv.(string)
		if !ok {
			return schemaRejected(doc, "kind must be a string", "/kind")
		}
		if k == "" {
			return schemaRejected(doc, "missing kind", "/kind")
		}
		kind = k
	}
	if kind == "" {
		return schemaRejected(doc, "missing kind", "/kind")
	}
	doc.Kind = kind

	if kv, present := v["key"]; present {
		k, ok := kv.(string)
		if !ok {
			return schemaRejected(doc, "key must be a string", "/key")
		}
		if k == "" {
			return schemaRejected(doc, "missing key", "/key")
		}
	} else {
		return schemaRejected(doc, "missing key", "/key")
	}

	if spec, present := v["spec"]; present {
		if _, ok := spec.(map[string]any); !ok {
			return schemaRejected(doc, "spec must be an object", "/spec")
		}
	}
	return doc, nil
}

// ResolveRefs has no per-document work in v1; the Reconciler resolves refs
// over the full candidate set so document ordering is irrelevant (C2).
func (r *Registry) ResolveRefs(ctx context.Context, doc ports.Document) error {
	return ctx.Err()
}

// schemaRejected records the failing JSON Pointer on the Document and returns an
// error matching ports.ErrRejected while preserving the pointer for the caller.
func schemaRejected(doc ports.Document, msg, pointer string) (ports.Document, error) {
	e := &ports.Error{
		Code:       ports.ErrRejected.Code,
		Message:    msg,
		HTTPStatus: ports.ErrRejected.HTTPStatus,
	}
	if pointer != "" {
		doc.Pointers = []string{pointer}
		e.Pointers = []string{pointer}
	}
	return doc, e
}
