package app

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// configDirFS is the assembly-layer adapter from an os directory to the
// config-reconciler writable media. The config package deliberately never
// imports os; this file is the only place that turns a document path into a
// filesystem path and performs the atomic write protocol
// (tmp -> fsync -> rename, docs/09 §3.2).
type configDirFS struct {
	dir string
}

func newConfigDirFS(dir string) configDirFS { return configDirFS{dir: dir} }

func (d configDirFS) Open(name string) (fs.File, error) {
	return os.DirFS(d.dir).Open(name)
}

// WriteFileAtomic writes one document without ever exposing a partial file.
// Files that carry secret/credential references are 0600; ordinary definitions
// are 0644 (docs/14 §1).
func (d configDirFS) WriteFileAtomic(name string, data []byte) error {
	target, err := d.target(name)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o750); err != nil {
		return err
	}
	mode := os.FileMode(0o644)
	if containsSecretRef(data) {
		mode = 0o600
	}
	tmp, err := os.CreateTemp(filepath.Dir(target), ".acp-config-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() {
		if tmpName != "" {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, target); err != nil {
		return err
	}
	tmpName = "" // renamed; nothing to clean up
	if dir, err := os.Open(filepath.Dir(target)); err == nil {
		_ = dir.Sync()
		_ = dir.Close()
	}
	return nil
}

// Remove deletes one document. It refuses the same paths as WriteFileAtomic so
// a caller cannot escape the config root through the writable media.
func (d configDirFS) Remove(name string) error {
	target, err := d.target(name)
	if err != nil {
		return err
	}
	if err := os.Remove(target); err != nil {
		return err
	}
	return nil
}

func (d configDirFS) target(name string) (string, error) {
	rel, err := cleanConfigRelPath(name)
	if err != nil {
		return "", err
	}
	return filepath.Join(d.dir, filepath.FromSlash(rel)), nil
}

// cleanConfigRelPath accepts a slash-separated relative *.json path with no
// empty, dot, traversal or hidden segments. It mirrors the provider's own
// validation as defense in depth: the API validates first, but the media must
// never write outside the config root even if a caller bypasses the API.
func cleanConfigRelPath(name string) (string, error) {
	if name == "" || strings.HasPrefix(name, "/") || strings.Contains(name, "\\") || filepath.IsAbs(name) {
		return "", fmt.Errorf("config: invalid document path %q", name)
	}
	clean := filepath.ToSlash(filepath.Clean(name))
	if clean != name || clean == "." || strings.HasPrefix(clean, "../") || !strings.HasSuffix(clean, ".json") {
		return "", fmt.Errorf("config: invalid document path %q", name)
	}
	for _, seg := range strings.Split(clean, "/") {
		if seg == "" || seg == "." || seg == ".." || strings.HasPrefix(seg, ".") {
			return "", fmt.Errorf("config: invalid document path %q", name)
		}
	}
	return clean, nil
}

func containsSecretRef(data []byte) bool {
	for _, marker := range [][]byte{[]byte(`"secret_ref"`), []byte(`"credential_ref"`), []byte(`"auth_ref"`)} {
		if bytes.Contains(data, marker) {
			return true
		}
	}
	return false
}
