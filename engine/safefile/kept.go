package safefile

import (
	"crypto/md5"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"sync"

	"gopkg.in/yaml.v3"
)

// WriteYAML writes v to path as YAML, whole or not at all, making the
// directory it is in when that is missing.
func WriteYAML(path string, v any) error { return writeAs(yaml.Marshal, path, v) }

// WriteJSON is WriteYAML in JSON, indented.
func WriteJSON(path string, v any) error {
	return writeAs(func(v any) ([]byte, error) { return json.MarshalIndent(v, "", "  ") }, path, v)
}

func writeAs(marshal func(any) ([]byte, error), path string, v any) error {
	data, err := marshal(v)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return Write(path, data, 0o644)
}

// Kept is a YAML file a store keeps in memory: read once, and written only
// when what it would say has changed — a store saves after every change it is
// asked for, and most of those (a heartbeat, a setting set to what it was)
// have nothing new to say. What goes wrong is logged: the store goes on with
// what it holds. The store's own lock covers what is saved; Kept's covers the
// file.
type Kept struct {
	Path string

	mu   sync.Mutex
	hash [md5.Size]byte // of what the file says
}

// Load reads the file into v; false when there is none, or it does not read.
func (k *Kept) Load(v any) bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	data, err := os.ReadFile(k.Path)
	if err != nil {
		if !os.IsNotExist(err) {
			log.Printf("[WARN] failed to read %s: %v", k.Path, err)
		}
		return false
	}
	if err := yaml.Unmarshal(data, v); err != nil {
		log.Printf("[WARN] failed to unmarshal %s: %v", k.Path, err)
		return false
	}
	k.hash = md5.Sum(data)
	return true
}

// Save writes v, if the file does not say it already.
func (k *Kept) Save(v any) {
	k.mu.Lock()
	defer k.mu.Unlock()
	data, err := yaml.Marshal(v)
	if err != nil {
		log.Printf("[WARN] failed to marshal %s: %v", k.Path, err)
		return
	}
	hash := md5.Sum(data)
	if hash == k.hash {
		return
	}
	if err := os.MkdirAll(filepath.Dir(k.Path), 0o755); err != nil {
		log.Printf("[WARN] failed to make the directory of %s: %v", k.Path, err)
		return
	}
	if err := Write(k.Path, data, 0o644); err != nil {
		log.Printf("[WARN] failed to write %s: %v", k.Path, err)
		return
	}
	k.hash = hash
}
