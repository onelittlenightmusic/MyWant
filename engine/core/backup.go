package mywant

// backup.go — the server's own backup: what ~/.mywant holds that could not
// be made again, as one zip, and put back from one.
//
//	manifest.json   when, by which server, every file in it (size, sha256),
//	                the content's hash (the same files, the same hash: a
//	                backup that need not be sent again), and the pictures of
//	                things (thing-art) by their hashes — kept apart, sent one
//	                at a time when added or changed (BackupThingArt)
//	customs.txt     what customs were installed (name, source, origin,
//	                version, commit) — not the customs themselves: installed
//	                again from it (mywant custom install)
//	config.yaml     with its environments' values taken out (secrets)
//	the rest        as they are, at their paths under ~/.mywant
//
// Left out: secrets, logs, caches, what is made again by itself (tiles, the
// GUI's builds, screenshots), old copies (.before-*, .bak, .demo), and the
// customs and pictures of things (above).
//
// Put back (RestoreBackup) into a pending directory, taken in when the server
// next starts (ApplyPendingRestore): a running server holds state.yaml and
// the rest in memory, and would write over them.

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// BackupFiles are the files kept, by their paths under ~/.mywant; a path
// ending in / is a directory, everything in it.
var BackupFiles = []string{
	// The wants, the murmurs, the notices (memory_db.go): the database as a
	// copy, its secrets emptied (BackupStateDB). A backup made before them
	// carries state.yaml, murmurs.json and notifications.yaml, put back as
	// files and taken into the tables at the next start.
	"state.db",
	// The kinds that change seldom, the person's own (resource_db.go).
	"resources.db",
	"characters.yaml", "character-spots.json",
	"thing-events.yaml",
	"kata-records.yaml",
	"translations.json",
	"notices.jsonl", "notice-ratings.jsonl", "notice-reads.jsonl", "notice-shown.jsonl", "theme-tells.jsonl",
	"irregular.jsonl",
	"push-decisions.jsonl",
	"payload-ledger.json",
	// What Laya and the robot learnt.
	"robot-initiative.jsonl", "robot-initiative-labels.jsonl", "robot-initiative-heads.json",
	"laya-params.jsonl", "laya-heads/",
	// Kept for good: bonds, stories (their days, memories).
	"want-contexts/", "stories/",
	"worlds/", "plans/", "acts/", "recipes/",
}

// backupSkip: names never kept, wherever they are.
func backupSkip(name string) bool {
	for _, mark := range []string{".before-", ".bak", ".demo", ".tmp", ".DS_Store", ".imported"} {
		if strings.Contains(name, mark) {
			return true
		}
	}
	return false
}

// BackupThingArtDir is where the pictures of things are, under ~/.mywant.
const BackupThingArtDir = "thing-art"

// BackupEntry is one file in a backup.
type BackupEntry struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// BackupManifest says what a backup holds.
type BackupManifest struct {
	Version     int           `json:"version"`
	GeneratedAt string        `json:"generated_at"`
	Server      string        `json:"server,omitempty"`
	ContentHash string        `json:"content_hash"`
	Files       []BackupEntry `json:"files"`
	// ThingArt: the pictures of things, by their hashes — not in the zip.
	ThingArt []BackupEntry `json:"thing_art,omitempty"`
}

// BeforeBackup is called first, to write out what is held in memory (the
// stories, the bonds) — set by the server.
var BeforeBackup func()

// backupSource is one file to put in: its path in the zip and its bytes.
type backupSource struct {
	path string
	data []byte
}

// backupSources reads what goes in, in a stable order.
func backupSources(home string) ([]backupSource, error) {
	var out []backupSource
	add := func(rel string) {
		data, err := os.ReadFile(filepath.Join(home, rel))
		if made := backupMadeFile(rel); made != nil {
			// Made, not read: the database copied, its secrets emptied.
			data, err = made(home)
		} else if strings.HasSuffix(rel, ".db") {
			// Another database in a directory kept (a world's things): the
			// same, a consistent copy.
			data, err = backupDB(home, rel)
		}
		if err == nil {
			out = append(out, backupSource{filepath.ToSlash(rel), backupRedact(rel, data)})
		}
	}
	for _, p := range BackupFiles {
		if !strings.HasSuffix(p, "/") {
			if !backupSkip(p) {
				add(p)
			}
			continue
		}
		root := filepath.Join(home, strings.TrimSuffix(p, "/"))
		_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || backupSkip(d.Name()) {
				return nil
			}
			if strings.HasSuffix(d.Name(), ".db-wal") || strings.HasSuffix(d.Name(), ".db-shm") {
				return nil // in the copy of its database
			}
			rel, _ := filepath.Rel(home, path)
			add(rel)
			return nil
		})
	}
	if data, err := backupConfig(home); err == nil {
		out = append(out, backupSource{"config.yaml", data})
	}
	if data, err := backupCustoms(home); err == nil {
		out = append(out, backupSource{"customs.txt", data})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].path < out[j].path })
	return out, nil
}

// BackupSecretKey: a key whose value looks like a credential — never sent
// out in a backup, wherever it is (a want's params and state, a world).
func BackupSecretKey(k string) bool {
	k = strings.ToLower(k)
	for _, needle := range []string{"secret", "token", "password", "passwd", "api_key", "apikey", "refresh", "private_key", "credential"} {
		if strings.Contains(k, needle) {
			return true
		}
	}
	return false
}

// backupRedact is a YAML or JSON file with every value under a secret key
// emptied (BackupSecretKey) — put back, the want asks for it again; YAML
// kept as it was written otherwise (its order, its comments). Another file,
// or one that does not read, as it is.
func backupRedact(rel string, data []byte) []byte {
	switch strings.ToLower(filepath.Ext(rel)) {
	case ".yaml", ".yml":
		var doc yaml.Node
		if yaml.Unmarshal(data, &doc) != nil {
			return data
		}
		if !redactNode(&doc) {
			return data
		}
		out, err := yaml.Marshal(&doc)
		if err != nil {
			return data
		}
		return out
	case ".json":
		var v any
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.UseNumber()
		if dec.Decode(&v) != nil {
			return data
		}
		if !redactValue(v) {
			return data
		}
		out, err := json.MarshalIndent(v, "", "  ")
		if err != nil {
			return data
		}
		return out
	}
	return data
}

// redactJSON is one JSON value with every value under a secret key emptied,
// and whether any was (a row of the database, BackupStateDB).
func redactJSON(data []byte) ([]byte, bool) {
	var v any
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if dec.Decode(&v) != nil || !redactValue(v) {
		return data, false
	}
	out, err := json.Marshal(v)
	if err != nil {
		return data, false
	}
	return out, true
}

// redactNode empties every scalar under a secret key; whether any was.
func redactNode(n *yaml.Node) bool {
	changed := false
	if n.Kind == yaml.MappingNode {
		for i := 0; i+1 < len(n.Content); i += 2 {
			k, v := n.Content[i], n.Content[i+1]
			if BackupSecretKey(k.Value) && v.Kind == yaml.ScalarNode && v.Value != "" {
				v.Value, v.Tag, v.Style = "", "!!str", yaml.DoubleQuotedStyle
				changed = true
				continue
			}
			changed = redactNode(v) || changed
		}
		return changed
	}
	for _, c := range n.Content {
		changed = redactNode(c) || changed
	}
	return changed
}

func redactValue(v any) bool {
	changed := false
	switch x := v.(type) {
	case map[string]any:
		for k, val := range x {
			if s, ok := val.(string); ok && s != "" && BackupSecretKey(k) {
				x[k] = ""
				changed = true
				continue
			}
			changed = redactValue(val) || changed
		}
	case []any:
		for _, val := range x {
			changed = redactValue(val) || changed
		}
	}
	return changed
}

// machineOnlyEnv: an environment of this machine only — OpenTelemetry's
// (OTEL_*): its receiver is here.
func machineOnlyEnv(name string) bool { return strings.HasPrefix(name, "OTEL_") }

// backupConfig is config.yaml with its environments' values taken out: the
// names kept, so it is plain which are to be set again.
func backupConfig(home string) ([]byte, error) {
	data, err := os.ReadFile(filepath.Join(home, "config.yaml"))
	if err != nil {
		return nil, err
	}
	var doc map[string]any
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	if env, ok := doc["environments"].(map[string]any); ok {
		for k := range env {
			env[k] = ""
			// Where this machine sends its traces (an OpenTelemetry receiver
			// beside it, docs/tracing.md): this machine's alone, not taken
			// elsewhere — the name either.
			if machineOnlyEnv(k) {
				delete(env, k)
			}
		}
	}
	delete(doc, "otel_endpoint")
	delete(doc, "public_url") // this machine's address, not the next one's
	return yaml.Marshal(doc)
}

// backupCustoms is what customs were installed, a line each:
// name<TAB>source<TAB>origin<TAB>version<TAB>commit.
func backupCustoms(home string) ([]byte, error) {
	data, err := os.ReadFile(filepath.Join(home, "customs.yaml"))
	if err != nil {
		return nil, err
	}
	var reg struct {
		Customs []struct {
			Name    string `yaml:"name"`
			Source  string `yaml:"source"`
			Origin  string `yaml:"origin"`
			Version string `yaml:"version"`
			Commit  string `yaml:"commit"`
		} `yaml:"customs"`
	}
	if err := yaml.Unmarshal(data, &reg); err != nil {
		return nil, err
	}
	var b strings.Builder
	b.WriteString("# The customs this server had: name, source, origin, version, commit.\n")
	b.WriteString("# Put back with: mywant custom install <source>\n")
	for _, c := range reg.Customs {
		fmt.Fprintf(&b, "%s\t%s\t%s\t%s\t%s\n", c.Name, c.Source, c.Origin, c.Version, c.Commit)
	}
	return []byte(b.String()), nil
}

func sha(data []byte) string {
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:])
}

// BackupThingArt lists the pictures of things, with their hashes.
func BackupThingArt(home string) []BackupEntry {
	var out []BackupEntry
	root := filepath.Join(home, BackupThingArtDir)
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || backupSkip(d.Name()) {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		out = append(out, BackupEntry{Path: filepath.ToSlash(rel), Size: int64(len(data)), SHA256: sha(data)})
		return nil
	})
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

// BuildBackupManifest is what a backup made now would hold, without making
// it — cheap enough to ask whether anything changed.
func BuildBackupManifest(home, server string) (BackupManifest, []backupSource, error) {
	if BeforeBackup != nil {
		BeforeBackup()
	}
	srcs, err := backupSources(home)
	if err != nil {
		return BackupManifest{}, nil, err
	}
	m := BackupManifest{Version: 1, GeneratedAt: time.Now().Format(time.RFC3339), Server: server}
	all := sha256.New()
	for _, s := range srcs {
		e := BackupEntry{Path: s.path, Size: int64(len(s.data)), SHA256: sha(s.data)}
		m.Files = append(m.Files, e)
		fmt.Fprintf(all, "%s %s\n", e.Path, e.SHA256)
	}
	m.ContentHash = hex.EncodeToString(all.Sum(nil))
	m.ThingArt = BackupThingArt(home)
	return m, srcs, nil
}

// BuildBackup writes the backup, as a zip, to w; and says what it holds.
func BuildBackup(home, server string, w io.Writer) (BackupManifest, error) {
	m, srcs, err := BuildBackupManifest(home, server)
	if err != nil {
		return m, err
	}
	zw := zip.NewWriter(w)
	mdata, _ := json.MarshalIndent(m, "", "  ")
	if err := writeZipFile(zw, "manifest.json", mdata); err != nil {
		return m, err
	}
	for _, s := range srcs {
		if err := writeZipFile(zw, s.path, s.data); err != nil {
			return m, err
		}
	}
	return m, zw.Close()
}

func writeZipFile(zw *zip.Writer, name string, data []byte) error {
	f, err := zw.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate, Modified: time.Now()})
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	return err
}

// BackupPendingDir is where a backup put back waits for the server to start.
const BackupPendingDir = "restore-pending"

// RestoreReport says what a backup put back holds, or would.
type RestoreReport struct {
	GeneratedAt string   `json:"generated_at"`
	Files       []string `json:"files"`
	// Customs: what was installed, to install again (customs.txt).
	Customs []string `json:"customs,omitempty"`
	// Skipped: what is not put back (config.yaml: its secrets are not in
	// it; customs.txt: installed again by hand).
	Skipped []string `json:"skipped,omitempty"`
	Pending bool     `json:"pending"`
}

// RestoreBackup reads a backup zip and, unless dryRun, puts it in the
// pending directory, taken in when the server next starts.
func RestoreBackup(home string, zipData []byte, dryRun bool) (RestoreReport, error) {
	var rep RestoreReport
	zr, err := zip.NewReader(bytes.NewReader(zipData), int64(len(zipData)))
	if err != nil {
		return rep, fmt.Errorf("not a backup zip: %w", err)
	}
	var m BackupManifest
	files := map[string][]byte{}
	for _, f := range zr.File {
		name := filepath.ToSlash(filepath.Clean(f.Name))
		if strings.HasPrefix(name, "../") || strings.HasPrefix(name, "/") || f.FileInfo().IsDir() {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return rep, err
		}
		data, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			return rep, err
		}
		files[name] = data
	}
	mdata, ok := files["manifest.json"]
	if !ok || json.Unmarshal(mdata, &m) != nil {
		return rep, fmt.Errorf("no manifest.json: not a MyWant backup")
	}
	rep.GeneratedAt = m.GeneratedAt
	for _, e := range m.Files {
		data, ok := files[e.Path]
		if !ok || sha(data) != e.SHA256 {
			return rep, fmt.Errorf("%s does not match its manifest", e.Path)
		}
		switch e.Path {
		case "config.yaml":
			rep.Skipped = append(rep.Skipped, e.Path+" (its secrets are not in it: kept as it is here)")
			continue
		case "customs.txt":
			for _, line := range strings.Split(string(data), "\n") {
				if line != "" && !strings.HasPrefix(line, "#") {
					rep.Customs = append(rep.Customs, line)
				}
			}
			rep.Skipped = append(rep.Skipped, e.Path+" (install them again: mywant custom install <source>)")
			continue
		}
		rep.Files = append(rep.Files, e.Path)
	}
	if dryRun {
		return rep, nil
	}
	pending := filepath.Join(home, BackupPendingDir)
	_ = os.RemoveAll(pending)
	for _, p := range rep.Files {
		dst := filepath.Join(pending, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
			return rep, err
		}
		if err := os.WriteFile(dst, files[p], 0644); err != nil {
			return rep, err
		}
	}
	rep.Pending = true
	return rep, nil
}

// ApplyPendingRestore takes in a backup put back (RestoreBackup), before the
// server reads ~/.mywant: each file over its own, what it replaced kept
// beside as .before-restore. Whether there was one.
func ApplyPendingRestore(home string) (int, error) {
	pending := filepath.Join(home, BackupPendingDir)
	if _, err := os.Stat(pending); err != nil {
		return 0, nil
	}
	n := 0
	err := filepath.WalkDir(pending, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(pending, path)
		dst := filepath.Join(home, rel)
		if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
			return err
		}
		if _, err := os.Stat(dst); err == nil {
			_ = os.Rename(dst, dst+".before-restore")
		}
		if strings.HasSuffix(rel, ".db") {
			// The log of the database it replaces must not be applied to it.
			for _, side := range []string{"-wal", "-shm"} {
				if _, err := os.Stat(dst + side); err == nil {
					_ = os.Rename(dst+side, dst+".before-restore"+side)
				}
			}
		}
		if err := os.Rename(path, dst); err != nil {
			return err
		}
		n++
		return nil
	})
	if err != nil {
		return n, err
	}
	return n, os.RemoveAll(pending)
}
