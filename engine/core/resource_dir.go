package mywant

// resource_dir.go — documents kept one row each, so they outlive the server.
//
// The robot's Plans and Acts (engine/server/plans.go, acts.go) are kept in
// resources.db beside where their directories were (~/.mywant/plans,
// ~/.mywant/acts): the table of the directory's name, a row a document, its
// JSON. An act is written again at each step, and that rewrites only its row
// — only when it changed. The files from before (<dir>/<name>.yaml) are taken
// in when first read, and renamed .imported.

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// ResourceDir is a kind's documents, named by the document's name. Path is
// the directory they were kept in, as files: their table is resources.db's
// beside it, named as it is.
type ResourceDir struct {
	Path string
}

// NewResourceDir is ~/.mywant/<kind>.
func NewResourceDir(kind string) *ResourceDir {
	return &ResourceDir{Path: filepath.Join(MyWantHomeDir(), kind)}
}

func (d *ResourceDir) table() (*KeptTable, error) {
	return ResourceTableIn(filepath.Dir(d.Path), filepath.Base(d.Path))
}

func checkResourceName(name string) error {
	if name == "" || strings.ContainsAny(name, `/\`) || name == "." || name == ".." {
		return fmt.Errorf("bad resource name %q", name)
	}
	return nil
}

// Save keeps the document as its row (written only when it changed).
func (d *ResourceDir) Save(name string, doc any) error {
	if err := checkResourceName(name); err != nil {
		return err
	}
	data, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	t, err := d.table()
	if err != nil {
		return err
	}
	return t.Put(name, data)
}

// Remove lets the document go; one already gone is no error.
func (d *ResourceDir) Remove(name string) error {
	if err := checkResourceName(name); err != nil {
		return err
	}
	t, err := d.table()
	if err != nil {
		return err
	}
	return t.Delete(name)
}

// Load reads every document, each handed to read as its bytes (JSON, which
// reads as YAML too), oldest first. One that read refuses is logged and
// passed over. Files from before in the directory are taken in first.
func (d *ResourceDir) Load(read func(data []byte) error) {
	t, err := d.table()
	if err != nil {
		log.Printf("[WARN] resources: %s: %v", d.Path, err)
		return
	}
	d.takeInFiles(t)
	_ = t.Each(func(name string, data []byte) error {
		if err := read(data); err != nil {
			log.Printf("[WARN] resources: %s/%s: %v", filepath.Base(d.Path), name, err)
		}
		return nil
	})
}

// takeInFiles keeps each <name>.yaml in the directory as a row, and renames
// it .imported.
func (d *ResourceDir) takeInFiles(t *KeptTable) {
	entries, err := os.ReadDir(d.Path)
	if err != nil {
		if !os.IsNotExist(err) {
			log.Printf("[WARN] resources: read %s: %v", d.Path, err)
		}
		return
	}
	n := 0
	for _, e := range entries {
		file := e.Name()
		if e.IsDir() || strings.HasPrefix(file, ".") || !strings.HasSuffix(file, ".yaml") {
			continue
		}
		path := filepath.Join(d.Path, file)
		data, err := os.ReadFile(path)
		var doc any
		if err == nil {
			err = yaml.Unmarshal(data, &doc)
		}
		var b []byte
		if err == nil {
			b, err = json.Marshal(doc)
		}
		if err == nil {
			err = t.Put(strings.TrimSuffix(file, ".yaml"), b)
		}
		if err == nil {
			err = os.Rename(path, path+".imported")
		}
		if err != nil {
			log.Printf("[WARN] resources: taking in %s: %v", path, err)
			continue
		}
		n++
	}
	if n > 0 {
		InfoLog("[RESOURCES] took %d from %s into resources.db (kept as .imported)", n, d.Path)
	}
}
