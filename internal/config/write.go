package config

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"go.yaml.in/yaml/v4"
)

// configKeys is the canonical key order for config.yaml. Existing keys keep
// their position when rewritten; missing keys are inserted following this
// order so the file stays scannable.
var configKeys = []string{"host", "port", "roots", "allowed_hosts", "scan_timeout", "autolink_workers"}

// WriteConfigFile validates cfg, then rewrites the config file at path with
// the new values. The existing file is edited as a yaml node tree so user
// comments, key order, and the schema directive survive; a missing file
// starts from the default template. The write is atomic (same-directory
// temp file, fsync, rename) and preserves the existing file's mode, so a
// crash mid-write cannot leave a truncated config behind. An invalid cfg
// is rejected before anything is written.
func WriteConfigFile(path string, cfg Config) error {
	candidate := cfg.Clone()
	if err := validateConfig(&candidate); err != nil {
		return fmt.Errorf("config: config file invalid: %w", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("config: read config file: %w", err)
		}
		data = []byte(defaultConfigTemplate)
	}
	if len(bytes.TrimSpace(data)) == 0 {
		data = []byte(defaultConfigTemplate)
	}

	var root yaml.Node
	if err := yaml.Unmarshal(data, &root); err != nil {
		return fmt.Errorf("config: parse config file: %w", err)
	}
	if len(root.Content) == 0 {
		return fmt.Errorf("config: parse config file: empty document")
	}
	doc := root.Content[0]
	if doc.Kind != yaml.MappingNode {
		return fmt.Errorf("config: parse config file: root is not a mapping")
	}

	values := map[string]*yaml.Node{
		"host":             encodeString(candidate.Host),
		"port":             encodeInt(candidate.Port),
		"roots":            encodeStringList(candidate.Roots),
		"allowed_hosts":    encodeStringList(candidate.AllowedHosts),
		"scan_timeout":     encodeString(candidate.ScanTimeout.String()),
		"autolink_workers": encodeInt(candidate.AutolinkWorkers),
	}

	for _, key := range configKeys {
		value := values[key]
		idx := mappingKeyIndex(doc, key)
		if idx >= 0 {
			old := doc.Content[idx+1]
			value.HeadComment = old.HeadComment
			value.LineComment = old.LineComment
			value.FootComment = old.FootComment
			doc.Content[idx+1] = value
			continue
		}
		keyNode := encodeString(key)
		at := insertionIndex(doc, key)
		doc.Content = append(doc.Content, nil, nil)
		copy(doc.Content[at+2:], doc.Content[at:len(doc.Content)-2])
		doc.Content[at] = keyNode
		doc.Content[at+1] = value
	}

	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&root); err != nil {
		return fmt.Errorf("config: encode config file: %w", err)
	}
	if err := enc.Close(); err != nil {
		return fmt.Errorf("config: encode config file: %w", err)
	}

	return writeFileAtomic(path, buf.Bytes())
}

func mappingKeyIndex(doc *yaml.Node, key string) int {
	for i := 0; i+1 < len(doc.Content); i += 2 {
		if doc.Content[i].Value == key {
			return i
		}
	}
	return -1
}

// insertionIndex returns the content index at which a new key belongs:
// before the first existing key that follows it in canonical order, or at
// the end when there is none.
func insertionIndex(doc *yaml.Node, key string) int {
	rank := make(map[string]int, len(configKeys))
	for i, k := range configKeys {
		rank[k] = i
	}
	for i := 0; i+1 < len(doc.Content); i += 2 {
		if r, ok := rank[doc.Content[i].Value]; ok && r > rank[key] {
			return i
		}
	}
	return len(doc.Content)
}

func encodeString(s string) *yaml.Node {
	n := &yaml.Node{}
	_ = n.Encode(s)
	return n
}

func encodeInt(n int) *yaml.Node {
	node := &yaml.Node{}
	_ = node.Encode(n)
	return node
}

func encodeStringList(items []string) *yaml.Node {
	node := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
	for _, item := range items {
		node.Content = append(node.Content, encodeString(item))
	}
	return node
}

// writeFileAtomic replaces path with data via a same-directory temp file
// that is chmodded to the existing file's mode (0644 for a new file),
// fsynced, and renamed over the original.
func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if dir == "" {
		dir = "."
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("config: create dir %q: %w", path, err)
	}

	mode := os.FileMode(0o644)
	if info, err := os.Stat(path); err == nil {
		mode = info.Mode().Perm()
	}

	tmp, err := os.CreateTemp(dir, ".config-*.tmp")
	if err != nil {
		return fmt.Errorf("config: create temp config file: %w", err)
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("config: write config file: %w", err)
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("config: chmod config file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("config: sync config file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("config: close config file: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("config: replace config file: %w", err)
	}
	syncDir(dir)
	return nil
}

func syncDir(dir string) {
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
}
