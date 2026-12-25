package mywant

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	_ "modernc.org/sqlite"
)

// The wants' memory in SQLite (~/.mywant/state.db): one row a want, its JSON
// as memory_format.go writes it (persistedWant). It replaced state.yaml,
// which was written whole — 5.2MB, five times a minute — when between two
// writes 2 of 95 wants had changed (7KB, 2026-12-25). A row is written only
// when its bytes or its place have changed, and a want gone is a row deleted.
//
// A state.yaml (or state.json) found beside it is taken in, all rows
// replaced, and renamed .imported: the first start after the move, and a
// backup put back (a backup still carries state.yaml — BackupStateYAML).

// memoryIsDB: the memory at path is a SQLite database.
func memoryIsDB(path string) bool {
	return strings.HasSuffix(strings.ToLower(path), ".db")
}

type memoryDB struct {
	path string
	db   *sql.DB
	mu   sync.Mutex
	// What each row holds now: its place and a hash of its bytes.
	rows map[string]memoryRow
}

type memoryRow struct {
	ord int
	sum [32]byte
}

var (
	memoryDBsMu sync.Mutex
	memoryDBs   = map[string]*memoryDB{}
)

// openMemoryDB is the database at path, one handle for the process, with a
// state.yaml beside it taken in first.
func openMemoryDB(path string) (*memoryDB, error) {
	memoryDBsMu.Lock()
	defer memoryDBsMu.Unlock()
	if m, ok := memoryDBs[path]; ok {
		return m, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1) // one writer; the rows are small and few
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS wants (id TEXT PRIMARY KEY, ord INTEGER NOT NULL, data BLOB NOT NULL)`); err != nil {
		db.Close()
		return nil, err
	}
	m := &memoryDB{path: path, db: db, rows: map[string]memoryRow{}}
	if err := m.readMarks(); err != nil {
		db.Close()
		return nil, err
	}
	if err := m.importBeside(); err != nil {
		ErrorLog("[MEMORY-DB] taking in the state file beside %s: %v", path, err)
	}
	memoryDBs[path] = m
	return m, nil
}

func (m *memoryDB) readMarks() error {
	rs, err := m.db.Query(`SELECT id, ord, data FROM wants`)
	if err != nil {
		return err
	}
	defer rs.Close()
	for rs.Next() {
		var id string
		var ord int
		var data []byte
		if err := rs.Scan(&id, &ord, &data); err != nil {
			return err
		}
		m.rows[id] = memoryRow{ord: ord, sum: sha256.Sum256(data)}
	}
	return rs.Err()
}

// importBeside takes in state.yaml / state.json from the same directory.
func (m *memoryDB) importBeside() error {
	dir := filepath.Dir(m.path)
	for _, name := range []string{"state.yaml", "state.json"} {
		src := filepath.Join(dir, name)
		data, err := os.ReadFile(src)
		if err != nil {
			continue
		}
		wants, err := unmarshalMemory(data, memoryIsJSON(src))
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		entries := make([]memoryEntry, 0, len(wants))
		seen := map[string]bool{}
		for _, w := range wants {
			if w == nil || seen[w.Metadata.ID] {
				continue
			}
			seen[w.Metadata.ID] = true
			b, err := encodeMemoryWant(w, true)
			if err != nil {
				return fmt.Errorf("%s: want %s: %w", name, w.Metadata.Name, err)
			}
			entries = append(entries, memoryEntry{id: w.Metadata.ID, data: b})
		}
		if err := m.sync(entries); err != nil {
			return err
		}
		if err := os.Rename(src, src+".imported"); err != nil {
			return err
		}
		InfoLog("[MEMORY-DB] took in %d wants from %s (kept as %s.imported)", len(entries), src, name)
		return nil
	}
	return nil
}

// memoryEntry is one want's row as it should be: its ID and JSON, in order.
type memoryEntry struct {
	id   string
	data []byte
}

// sync makes the table the entries, in their order: rows written only where
// they differ, rows of wants not among them deleted. One transaction.
func (m *memoryDB) sync(entries []memoryEntry) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	type change struct {
		id   string
		ord  int
		data []byte // nil: only the place moved
		sum  [32]byte
	}
	var changes []change
	present := make(map[string]bool, len(entries))
	for i, e := range entries {
		present[e.id] = true
		sum := sha256.Sum256(e.data)
		old, ok := m.rows[e.id]
		switch {
		case !ok || old.sum != sum:
			changes = append(changes, change{e.id, i, e.data, sum})
		case old.ord != i:
			changes = append(changes, change{e.id, i, nil, sum})
		}
	}
	var gone []string
	for id := range m.rows {
		if !present[id] {
			gone = append(gone, id)
		}
	}
	if len(changes) == 0 && len(gone) == 0 {
		return nil
	}
	tx, err := m.db.Begin()
	if err != nil {
		return err
	}
	for _, c := range changes {
		if c.data == nil {
			_, err = tx.Exec(`UPDATE wants SET ord = ? WHERE id = ?`, c.ord, c.id)
		} else {
			_, err = tx.Exec(`INSERT INTO wants (id, ord, data) VALUES (?, ?, ?) ON CONFLICT(id) DO UPDATE SET ord = excluded.ord, data = excluded.data`, c.id, c.ord, c.data)
		}
		if err != nil {
			tx.Rollback()
			return err
		}
	}
	for _, id := range gone {
		if _, err := tx.Exec(`DELETE FROM wants WHERE id = ?`, id); err != nil {
			tx.Rollback()
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	for _, c := range changes {
		m.rows[c.id] = memoryRow{ord: c.ord, sum: c.sum}
	}
	for _, id := range gone {
		delete(m.rows, id)
	}
	return nil
}

// prune deletes the rows of wants not in keep.
func (m *memoryDB) prune(keep map[string]bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	var gone []string
	for id := range m.rows {
		if !keep[id] {
			gone = append(gone, id)
		}
	}
	if len(gone) == 0 {
		return nil
	}
	tx, err := m.db.Begin()
	if err != nil {
		return err
	}
	for _, id := range gone {
		if _, err := tx.Exec(`DELETE FROM wants WHERE id = ?`, id); err != nil {
			tx.Rollback()
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	for _, id := range gone {
		delete(m.rows, id)
	}
	return nil
}

// jsonList is the rows, in order, as one JSON array (memory_format.go's form).
func (m *memoryDB) jsonList() ([]byte, error) {
	rs, err := m.db.Query(`SELECT data FROM wants ORDER BY ord, id`)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	var buf bytes.Buffer
	buf.WriteByte('[')
	n := 0
	for rs.Next() {
		var data []byte
		if err := rs.Scan(&data); err != nil {
			return nil, err
		}
		if n > 0 {
			buf.WriteByte(',')
		}
		buf.Write(data)
		n++
	}
	if err := rs.Err(); err != nil {
		return nil, err
	}
	buf.WriteByte(']')
	return buf.Bytes(), nil
}

// load is the wants the rows hold.
func (m *memoryDB) load() ([]*Want, error) {
	data, err := m.jsonList()
	if err != nil {
		return nil, err
	}
	return unmarshalMemory(data, true)
}

// BackupStateYAML is the wants of the memory database at home/state.db as
// state.yaml was written, for a backup ("" and nil when there is none).
func BackupStateYAML(home string) ([]byte, error) {
	path := filepath.Join(home, "state.db")
	if _, err := os.Stat(path); err != nil {
		return nil, err
	}
	m, err := openMemoryDB(path)
	if err != nil {
		return nil, err
	}
	wants, err := m.load()
	if err != nil {
		return nil, err
	}
	return marshalMemory(wants, false)
}
