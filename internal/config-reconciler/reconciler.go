package config

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"path"
	"sort"

	"acpprod/internal/ports"
)

// Reconciler validates a whole candidate snapshot and commits it in a single
// transaction. All-or-nothing: if any document fails schema or reference
// validation, nothing is written (C2/C4).
type Reconciler struct {
	provider  ports.ConfigProvider
	schema    *Registry
	store     ports.ResourceStore
	conflicts ConflictRecorder
}

// ConflictRecorder persists a failed file-side CAS attempt. It is optional: a
// reconciler without one still reports config_conflict(409), it just cannot
// preserve the losing version (docs/09 §3.3). The port keeps the reconciler
// free of any storage dependency.
type ConflictRecorder interface {
	RecordConfigConflict(ctx context.Context, c ports.ConfigConflict) error
}

func NewReconciler(provider ports.ConfigProvider, schema *Registry, store ports.ResourceStore) *Reconciler {
	return &Reconciler{provider: provider, schema: schema, store: store}
}

// SetConflictRecorder wires the optional conflict sink. It must be called
// before Apply; the assembly layer does so once at construction time.
func (r *Reconciler) SetConflictRecorder(rec ConflictRecorder) { r.conflicts = rec }

type loadedDoc struct {
	// pointerBase is the JSON Pointer prefix for this document: /items/<file
	// index> for a legacy single document, or /items/<item index> for an entry
	// in an ItemsFile envelope (docs/14 §1–§2).
	pointerBase string
	path        string
	doc         ports.Document
}

// Apply loads, validates, resolves refs, then commits atomically. It returns
// the new generation on success.
func (r *Reconciler) Apply(ctx context.Context) (uint64, error) {
	snap, err := r.provider.Load(ctx)
	if err != nil {
		return 0, err
	}
	items, err := r.validateSnapshot(ctx, snap.Files)
	if err != nil {
		return 0, err
	}

	// Capture the failing document so a CAS conflict can preserve both versions
	// after the transaction has rolled back.
	var failed *loadedDoc
	var expectedGen uint64
	err = r.store.Tx(ctx, func(tx ports.Tx) error {
		for _, it := range items {
			ref := ports.ResourceRef{Kind: it.doc.Kind, Key: keyOf(it.doc)}
			expected, gerr := expectedGeneration(ctx, tx, ref)
			if gerr != nil {
				return gerr
			}
			res := ports.Resource{Ref: ref, Generation: expected, Spec: it.doc.Value}
			if _, perr := tx.Put(ctx, res, expected); perr != nil {
				failed = &it
				expectedGen = expected
				return perr
			}
		}
		return nil
	})
	if err != nil {
		if isCASConflict(err) && r.conflicts != nil && failed != nil {
			if recErr := r.recordConflict(ctx, snap, *failed, expectedGen); recErr != nil {
				// The conflict is real and must stay a 409; do not mask it with
				// a 500. The record failure is carried in the message so it is
				// never silent (docs/09 §3.3: losing version is preserved).
				return 0, &ports.Error{
					Code: "config_conflict", HTTPStatus: 409,
					Message: err.Error() + "; conflict record failed: " + recErr.Error(),
				}
			}
		}
		return 0, applyError(err)
	}
	return snap.Generation + 1, nil
}

// recordConflict preserves both sides of a failed CAS: the file snapshot that
// was being applied (losing), and the committed resource row that won. The
// record is written after the transaction has rolled back, so it cannot make a
// rejected bundle partially visible; it is also not atomic with the apply
// attempt — a crash before the record leaves no conflict file, which is why the
// recorder error is surfaced instead of swallowed.
func (r *Reconciler) recordConflict(ctx context.Context, candidate ports.Snapshot, it loadedDoc, expected uint64) error {
	ref := ports.ResourceRef{Kind: it.doc.Kind, Key: keyOf(it.doc)}
	current, err := r.store.Get(ctx, ref)
	if err != nil && !errors.Is(err, ports.ErrNotFound) {
		return err
	}
	var currentDoc []byte
	var currentGen uint64
	if err == nil {
		currentGen = current.Generation
		if raw, merr := json.Marshal(current.Spec); merr == nil {
			currentDoc = raw
		}
	}
	raw := candidate.Files[it.path]
	return r.conflicts.RecordConfigConflict(ctx, ports.ConfigConflict{
		Key:                keyOf(it.doc),
		Kind:               it.doc.Kind,
		FilePath:           it.path,
		FileHash:           hashDocument(raw),
		ExpectedGeneration: expected,
		CurrentGeneration:  currentGen,
		ProviderGeneration: candidate.Generation,
		LosingFiles:        cloneDocumentSet(candidate.Files),
		CurrentDocument:    currentDoc,
	})
}

func isCASConflict(err error) bool {
	return errors.Is(err, ports.ErrConflict) || errors.Is(err, ports.ErrPrecondition)
}

// hashDocument is the per-document content hash recorded with a conflict
// (sha256 hex), matching the file_hash field in docs/09 §3.3.
func hashDocument(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func cloneDocumentSet(files map[string][]byte) map[string][]byte {
	out := make(map[string][]byte, len(files))
	for name, raw := range files {
		out[name] = append([]byte(nil), raw...)
	}
	return out
}

// ValidateSnapshot validates a candidate document set with the same expansion,
// duplicate-key and cross-file reference rules Apply uses, without writing
// anything. The apply surface uses it to reject an in-memory bundle before the
// provider media is touched (all-or-nothing at bundle level, docs/09 §3.2).
func (r *Reconciler) ValidateSnapshot(ctx context.Context, files map[string][]byte) error {
	_, err := r.validateSnapshot(ctx, files)
	return err
}

// validateSnapshot expands every file in sorted path order, rejects duplicate
// resource keys, then checks cross-file references over the whole candidate
// set. Pointer bases are the sorted file index for legacy documents and the
// in-file item index for ItemsFile entries, independent of map iteration order.
func (r *Reconciler) validateSnapshot(ctx context.Context, files map[string][]byte) ([]loadedDoc, error) {
	paths := make([]string, 0, len(files))
	for p := range files {
		paths = append(paths, p)
	}
	sort.Strings(paths)

	var items []loadedDoc
	for i, p := range paths {
		docs, derr := r.expandFile(ctx, p, i, files[p])
		if derr != nil {
			return nil, derr
		}
		items = append(items, docs...)
	}

	present := make(map[string]bool, len(items))
	for _, it := range items {
		id := it.doc.Kind + "\x00" + keyOf(it.doc)
		if present[id] {
			return nil, prefixPointer(configInvalid("duplicate "+it.doc.Kind+" key "+keyOf(it.doc), "/key"), it.pointerBase)
		}
		present[id] = true
	}

	for _, it := range items {
		if rerr := checkRefs(it.doc, present); rerr != nil {
			return nil, prefixPointer(rerr, it.pointerBase)
		}
	}
	return items, nil
}

// expandFile turns one config file into zero or more documents. ItemsFile
// envelopes ({version, items:[{key,spec}]}) expand to one document per item;
// legacy single documents ({kind,key,spec}) stay one document. The pointer
// prefix is the sorted file index for a legacy document (backward compatible)
// and the in-file item index for an ItemsFile entry (docs/14 §2).
func (r *Reconciler) expandFile(ctx context.Context, file string, fileIndex int, raw []byte) ([]loadedDoc, error) {
	if isItemsFile(raw) {
		return r.expandItemsFile(ctx, file, raw)
	}
	d, verr := r.schema.Validate(ctx, kindOf(raw), raw)
	if verr != nil {
		// The registry reports ports.ErrRejected; the apply surface uses the
		// stable config_invalid code with an /items/N pointer (error-catalog §10).
		return nil, prefixPointer(asConfigInvalid(verr), "/items/"+itoa(fileIndex))
	}
	return []loadedDoc{{pointerBase: "/items/" + itoa(fileIndex), path: file, doc: d}}, nil
}

// expandItemsFile decodes an ItemsFile envelope and validates each item as a
// single document of the kind implied by the file name. A failure points at the
// in-file item (/items/<N>/...), never the file's position in the snapshot.
func (r *Reconciler) expandItemsFile(ctx context.Context, file string, raw []byte) ([]loadedDoc, error) {
	kind := kindForFile(file)
	if kind == "" {
		return nil, configInvalid("items file "+path.Base(file)+" has no known resource kind", "/items")
	}
	var env map[string]json.RawMessage
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, configInvalid("invalid JSON: "+err.Error(), "")
	}
	verRaw, ok := env["version"]
	if !ok {
		return nil, configInvalid("missing version", "/version")
	}
	var version int
	if err := json.Unmarshal(verRaw, &version); err != nil || version != 1 {
		return nil, configInvalid("version must be 1", "/version")
	}
	itemsRaw, ok := env["items"]
	if !ok {
		return nil, configInvalid("missing items", "/items")
	}
	var list []json.RawMessage
	if err := json.Unmarshal(itemsRaw, &list); err != nil || list == nil {
		return nil, configInvalid("items must be an array", "/items")
	}

	out := make([]loadedDoc, 0, len(list))
	for i, itemRaw := range list {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		base := "/items/" + itoa(i)
		var item map[string]json.RawMessage
		if err := json.Unmarshal(itemRaw, &item); err != nil || item == nil {
			return nil, configInvalid("item must be an object", base)
		}
		keyRaw, ok := item["key"]
		if !ok {
			return nil, configInvalid("missing key", base+"/key")
		}
		var key string
		if err := json.Unmarshal(keyRaw, &key); err != nil || key == "" {
			return nil, configInvalid("key must be a non-empty string", base+"/key")
		}
		specRaw, ok := item["spec"]
		if !ok {
			return nil, configInvalid("missing spec", base+"/spec")
		}
		var spec map[string]any
		if err := json.Unmarshal(specRaw, &spec); err != nil || spec == nil {
			return nil, configInvalid("spec must be an object", base+"/spec")
		}

		synth := map[string]any{"kind": kind, "key": key, "spec": spec}
		if nameRaw, ok := item["name"]; ok {
			var name string
			if err := json.Unmarshal(nameRaw, &name); err == nil {
				synth["name"] = name
			}
		}
		if labelsRaw, ok := item["labels"]; ok {
			var labels map[string]string
			if err := json.Unmarshal(labelsRaw, &labels); err == nil {
				synth["labels"] = labels
			}
		}
		encoded, cerr := json.Marshal(synth)
		if cerr != nil {
			return nil, configInvalid("cannot encode item: "+cerr.Error(), base)
		}
		d, verr := r.schema.Validate(ctx, kind, encoded)
		if verr != nil {
			return nil, prefixPointer(asConfigInvalid(verr), base)
		}
		out = append(out, loadedDoc{pointerBase: base, path: file, doc: d})
	}
	return out, nil
}

// isItemsFile reports whether raw is an ItemsFile envelope rather than a legacy
// single document. The two are disjoint: an ItemsFile has a top-level items
// array and no top-level kind.
func isItemsFile(raw []byte) bool {
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(raw, &probe); err != nil {
		return false
	}
	_, hasItems := probe["items"]
	_, hasKind := probe["kind"]
	return hasItems && !hasKind
}

// itemsFileKinds maps the well-known config file name to the resource kind its
// items define (docs/14 §1). The kind is a property of the file, not the item.
var itemsFileKinds = map[string]string{
	"agents.json":       "agent",
	"senders.json":      "sender",
	"sender-pools.json": "sender_pool",
	"triggers.json":     "trigger",
	"webhooks.json":     "webhook",
	"channels.json":     "channel",
	"bindings.json":     "binding",
	"sessions.json":     "session",
}

func kindForFile(file string) string { return itemsFileKinds[path.Base(file)] }

// expectedGeneration reads the current generation so the following Put is a CAS
// against it. A missing resource is created with expected generation 0.
func expectedGeneration(ctx context.Context, tx ports.Tx, ref ports.ResourceRef) (uint64, error) {
	cur, err := tx.Get(ctx, ref)
	switch {
	case err == nil:
		return cur.Generation, nil
	case errors.Is(err, ports.ErrNotFound):
		return 0, nil
	default:
		return 0, err
	}
}

// applyError maps a generation/CAS mismatch to config_conflict(409); the
// transaction has already rolled back, so nothing is committed.
func applyError(err error) error {
	if errors.Is(err, ports.ErrConflict) || errors.Is(err, ports.ErrPrecondition) {
		return &ports.Error{Code: "config_conflict", Message: err.Error(), HTTPStatus: 409}
	}
	return err
}

// asConfigInvalid re-codes a validation rejection as config_invalid(422) while
// preserving its JSON Pointers for prefixing.
func asConfigInvalid(err error) error {
	var pe *ports.Error
	if !errors.As(err, &pe) {
		return &ports.Error{Code: "config_invalid", Message: err.Error(), HTTPStatus: 422}
	}
	return &ports.Error{
		Code:       "config_invalid",
		Message:    pe.Message,
		HTTPStatus: 422,
		Pointers:   append([]string(nil), pe.Pointers...),
	}
}

func configInvalid(msg, pointer string) *ports.Error {
	e := &ports.Error{Code: "config_invalid", Message: msg, HTTPStatus: 422}
	if pointer != "" {
		e.Pointers = []string{pointer}
	}
	return e
}

func kindOf(raw []byte) string {
	var probe struct {
		Kind string `json:"kind"`
	}
	_ = json.Unmarshal(raw, &probe)
	return probe.Kind
}

func keyOf(doc ports.Document) string {
	if v, ok := doc.Value["key"].(string); ok {
		return v
	}
	return ""
}

// checkRefs validates the top-level spec.session / spec.agent references
// against the candidate set. A dangling reference returns config_invalid with
// a JSON Pointer to the offending field.
func checkRefs(doc ports.Document, present map[string]bool) error {
	spec, ok := doc.Value["spec"].(map[string]any)
	if !ok {
		return nil
	}
	for _, field := range []string{"session", "agent"} {
		v, ok := spec[field]
		if !ok {
			continue
		}
		key, ok := v.(string)
		if !ok || key == "" {
			continue
		}
		if !present[field+"\x00"+key] {
			return configInvalid("dangling "+field+" reference "+key, "/spec/"+field)
		}
	}
	return nil
}

// prefixPointer rewrites every JSON Pointer on err to live under prefix.
func prefixPointer(err error, prefix string) error {
	var pe *ports.Error
	if !errors.As(err, &pe) {
		return err
	}
	n := *pe
	if len(pe.Pointers) > 0 {
		pts := make([]string, len(pe.Pointers))
		for i, p := range pe.Pointers {
			pts[i] = prefix + p
		}
		n.Pointers = pts
	} else {
		n.Pointers = []string{prefix}
	}
	return &n
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var buf [20]byte
	pos := len(buf)
	for i > 0 {
		pos--
		buf[pos] = byte('0' + i%10)
		i /= 10
	}
	return string(buf[pos:])
}
