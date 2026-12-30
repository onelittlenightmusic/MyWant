package mywant

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	_ "modernc.org/sqlite"
)

// The server's keeping in SQLite (~/.mywant/state.db): tables of rows, each
// row one thing kept — a want, a murmur, a notice — as its own bytes, in an
// order. A row is written only when its bytes or its place have changed, and
// a thing gone is a row deleted. Files written whole on every change had
// these: state.yaml (5.2MB five times a minute, when 2 of 95 wants had
// changed — 7KB, 2026-12-25), murmurs.json (3.7MB for each murmur said,
// heard or answered), notifications.yaml (1.8MB for each notice and read).
//
// The file a table replaced, found beside it, is taken in — the table made
// what it holds — and renamed .imported: the first start after the move,
// and a backup put back (a backup still carries the files, made from the
// tables: BackupStateYAML, RegisterBackupFile).

// memoryIsDB: the memory at path is a SQLite database.
func memoryIsDB(path string) bool {
	return strings.HasSuffix(strings.ToLower(path), ".db")
}

type memoryDB struct {
	path   string
	db     *sql.DB
	mu     sync.Mutex
	tables map[string]*KeptTable
}

var (
	memoryDBsMu sync.Mutex
	memoryDBs   = map[string]*memoryDB{}
)

// openMemoryDB is the database at path, one handle for the process, with a
// state.yaml beside it taken into its wants first.
func openMemoryDB(path string) (*memoryDB, error) {
	path = filepath.Clean(path)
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
	m := &memoryDB{path: path, db: db, tables: map[string]*KeptTable{}}
	// The wants' database (state.db, or a test's own): its wants table, and
	// a state.yaml beside it taken in. Others (resources.db, a world's
	// things) hold other kinds.
	if filepath.Base(path) != ResourcesDBFile && !isWorldDB(path) {
		if _, err := m.table("wants"); err != nil {
			db.Close()
			return nil, err
		}
		if err := m.importStateFile(); err != nil {
			ErrorLog("[MEMORY-DB] taking in the state file beside %s: %v", path, err)
		}
	}
	memoryDBs[path] = m
	return m, nil
}

// HomeStore is the database in ~/.mywant (state.db), where the server keeps
// what its tables hold.
func HomeStore() (*memoryDB, error) {
	return openMemoryDB(filepath.Join(MyWantHomeDir(), "state.db"))
}

var tableName = regexp.MustCompile(`^[a-z_]+$`)

// table is the table of that name, made if it is not there.
func (m *memoryDB) table(name string) (*KeptTable, error) {
	if !tableName.MatchString(name) {
		return nil, fmt.Errorf("table name %q", name)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if t, ok := m.tables[name]; ok {
		return t, nil
	}
	if _, err := m.db.Exec(`CREATE TABLE IF NOT EXISTS ` + name + ` (id TEXT PRIMARY KEY, ord INTEGER NOT NULL, data BLOB NOT NULL)`); err != nil {
		return nil, err
	}
	t := &KeptTable{db: m.db, name: name, rows: map[string]keptRow{}}
	if err := t.readMarks(); err != nil {
		return nil, err
	}
	m.tables[name] = t
	return t, nil
}

// Table is the home store's table of that name.
func Table(name string) (*KeptTable, error) {
	m, err := HomeStore()
	if err != nil {
		return nil, err
	}
	return m.table(name)
}

// KeptTable is one table: rows by ID, in order, each its bytes.
type KeptTable struct {
	db   *sql.DB
	name string
	mu   sync.Mutex
	rows map[string]keptRow // what each row holds now
	last int                // the highest place
}

type keptRow struct {
	ord int
	sum [32]byte
}

// KeptRow is one row as it should be.
type KeptRow struct {
	ID   string
	Data []byte
}

func (t *KeptTable) readMarks() error {
	rs, err := t.db.Query(`SELECT id, ord, data FROM ` + t.name)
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
		t.rows[id] = keptRow{ord: ord, sum: sha256.Sum256(data)}
		t.last = max(t.last, ord)
	}
	return rs.Err()
}

// Sync makes the table these rows, in their order: written only where they
// differ, rows not among them deleted. One transaction.
//
// A row keeps its place number while the order holds — the oldest going and
// a new one coming last move no other row (a log at its cap: numbering by
// position rewrote all 500 notices for each one added, 2.3MB for five). Only
// when the order has changed are they numbered again.
func (t *KeptTable) Sync(rows []KeptRow) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	present := make(map[string]bool, len(rows))
	uniq := make([]KeptRow, 0, len(rows))
	for _, r := range rows {
		if !present[r.ID] { // the same ID twice: the first is kept
			present[r.ID] = true
			uniq = append(uniq, r)
		}
	}
	// The order holds when the rows already there come in rising place and
	// every new row comes after them all.
	holds, prev, newSeen := true, -1, false
	for _, r := range uniq {
		old, ok := t.rows[r.ID]
		if !ok {
			newSeen = true
			continue
		}
		if newSeen || old.ord <= prev {
			holds = false
			break
		}
		prev = old.ord
	}
	next := t.last + 1
	var changes []keptChange
	for i, r := range uniq {
		sum := sha256.Sum256(r.Data)
		old, ok := t.rows[r.ID]
		ord := i
		if holds {
			if ok {
				ord = old.ord
			} else {
				ord = next
				next++
			}
		}
		switch {
		case !ok || old.sum != sum:
			changes = append(changes, keptChange{r.ID, ord, r.Data, sum})
		case old.ord != ord:
			changes = append(changes, keptChange{r.ID, ord, nil, sum})
		}
	}
	var gone []string
	for id := range t.rows {
		if !present[id] {
			gone = append(gone, id)
		}
	}
	if err := t.apply(changes, gone); err != nil {
		return err
	}
	if holds {
		t.last = max(t.last, next-1)
	} else {
		t.last = len(uniq) - 1
	}
	return nil
}

// SyncSet makes the rows these, their order of no account: a changed row
// written in its place, a new one last, a row not among them deleted — no
// other row renumbered (Sync would, when a new one does not come last).
func (t *KeptTable) SyncSet(rows []KeptRow) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	present := make(map[string]bool, len(rows))
	next := t.last + 1
	var changes []keptChange
	for _, r := range rows {
		if present[r.ID] {
			continue
		}
		present[r.ID] = true
		sum := sha256.Sum256(r.Data)
		old, ok := t.rows[r.ID]
		switch {
		case !ok:
			changes = append(changes, keptChange{r.ID, next, r.Data, sum})
			next++
		case old.sum != sum:
			changes = append(changes, keptChange{r.ID, old.ord, r.Data, sum})
		}
	}
	var gone []string
	for id := range t.rows {
		if !present[id] {
			gone = append(gone, id)
		}
	}
	if err := t.apply(changes, gone); err != nil {
		return err
	}
	t.last = max(t.last, next-1)
	return nil
}

// Put writes one row: its bytes changed, or a new row, placed last.
func (t *KeptTable) Put(id string, data []byte) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	sum := sha256.Sum256(data)
	ord := t.last + 1
	if old, ok := t.rows[id]; ok {
		if old.sum == sum {
			return nil
		}
		ord = old.ord
	}
	if err := t.apply([]keptChange{{id, ord, data, sum}}, nil); err != nil {
		return err
	}
	t.last = max(t.last, ord)
	return nil
}

// Delete deletes these rows.
func (t *KeptTable) Delete(ids ...string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	var gone []string
	for _, id := range ids {
		if _, ok := t.rows[id]; ok {
			gone = append(gone, id)
		}
	}
	return t.apply(nil, gone)
}

// Keep deletes the rows of IDs not in keep.
func (t *KeptTable) Keep(keep map[string]bool) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	var gone []string
	for id := range t.rows {
		if !keep[id] {
			gone = append(gone, id)
		}
	}
	return t.apply(nil, gone)
}

type keptChange struct {
	id   string
	ord  int
	data []byte // nil: only the place moved
	sum  [32]byte
}

func (t *KeptTable) apply(changes []keptChange, gone []string) error {
	if len(changes) == 0 && len(gone) == 0 {
		return nil
	}
	tx, err := t.db.Begin()
	if err != nil {
		return err
	}
	for _, c := range changes {
		if c.data == nil {
			_, err = tx.Exec(`UPDATE `+t.name+` SET ord = ? WHERE id = ?`, c.ord, c.id)
		} else {
			_, err = tx.Exec(`INSERT INTO `+t.name+` (id, ord, data) VALUES (?, ?, ?) ON CONFLICT(id) DO UPDATE SET ord = excluded.ord, data = excluded.data`, c.id, c.ord, c.data)
		}
		if err != nil {
			tx.Rollback()
			return err
		}
	}
	for _, id := range gone {
		if _, err := tx.Exec(`DELETE FROM `+t.name+` WHERE id = ?`, id); err != nil {
			tx.Rollback()
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	for _, c := range changes {
		t.rows[c.id] = keptRow{ord: c.ord, sum: c.sum}
	}
	for _, id := range gone {
		delete(t.rows, id)
	}
	return nil
}

// Each calls fn with every row's bytes, in order. The rows are read whole
// first: the store has one connection, held while rows are read, so fn may
// write (Put, Delete) without waiting on itself.
func (t *KeptTable) Each(fn func(id string, data []byte) error) error {
	type row struct {
		id   string
		data []byte
	}
	var rows []row
	rs, err := t.db.Query(`SELECT id, data FROM ` + t.name + ` ORDER BY ord, id`)
	if err != nil {
		return err
	}
	for rs.Next() {
		var r row
		if err := rs.Scan(&r.id, &r.data); err != nil {
			rs.Close()
			return err
		}
		rows = append(rows, r)
	}
	err = rs.Err()
	rs.Close()
	if err != nil {
		return err
	}
	for _, r := range rows {
		if err := fn(r.id, r.data); err != nil {
			return err
		}
	}
	return nil
}

// JSONList is the rows, in order, as one JSON array (each row is JSON).
func (t *KeptTable) JSONList() ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteByte('[')
	n := 0
	err := t.Each(func(_ string, data []byte) error {
		if n > 0 {
			buf.WriteByte(',')
		}
		buf.Write(data)
		n++
		return nil
	})
	if err != nil {
		return nil, err
	}
	buf.WriteByte(']')
	return buf.Bytes(), nil
}

// TakeIn makes the table what the file at path holds, when it is there
// (rows read from its bytes), and renames it .imported. Whether it did.
func (t *KeptTable) TakeIn(path string, rows func([]byte) ([]KeptRow, error)) (bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return false, nil
	}
	rs, err := rows(data)
	if err != nil {
		return false, fmt.Errorf("%s: %w", filepath.Base(path), err)
	}
	seen := make(map[string]bool, len(rs))
	uniq := rs[:0]
	for _, r := range rs {
		if r.ID != "" && !seen[r.ID] {
			seen[r.ID] = true
			uniq = append(uniq, r)
		}
	}
	if err := t.Sync(uniq); err != nil {
		return false, err
	}
	if err := os.Rename(path, path+".imported"); err != nil {
		return false, err
	}
	InfoLog("[MEMORY-DB] took %d rows into %s from %s (kept as %s.imported)", len(uniq), t.name, path, filepath.Base(path))
	return true, nil
}

// ── the wants ───────────────────────────────────────────────────────────────

func (m *memoryDB) wants() *KeptTable {
	t, _ := m.table("wants") // made when the database was opened
	return t
}

// importStateFile takes in state.yaml / state.json from the same directory.
func (m *memoryDB) importStateFile() error {
	dir := filepath.Dir(m.path)
	for _, name := range []string{"state.yaml", "state.json"} {
		src := filepath.Join(dir, name)
		took, err := m.wants().TakeIn(src, func(data []byte) ([]KeptRow, error) {
			wants, err := unmarshalMemory(data, memoryIsJSON(src))
			if err != nil {
				return nil, err
			}
			rows := make([]KeptRow, 0, len(wants))
			for _, w := range wants {
				if w == nil {
					continue
				}
				b, err := encodeMemoryWant(w, true)
				if err != nil {
					return nil, fmt.Errorf("want %s: %w", w.Metadata.Name, err)
				}
				rows = append(rows, KeptRow{ID: w.Metadata.ID, Data: b})
			}
			return rows, nil
		})
		if err != nil || took {
			return err
		}
	}
	return nil
}

// load is the wants the rows hold.
func (m *memoryDB) load() ([]*Want, error) {
	data, err := m.wants().JSONList()
	if err != nil {
		return nil, err
	}
	return unmarshalMemory(data, true)
}

// BackupStateDB is the database at home/state.db as a backup carries it:
// a consistent copy (VACUUM INTO, while the server writes on), every row's
// values under a secret key emptied (BackupSecretKey, as in any file kept).
func BackupStateDB(home string) ([]byte, error) { return backupDB(home, "state.db") }

// backupDB is the database home/file as a backup carries it (BackupStateDB).
func backupDB(home, file string) ([]byte, error) {
	path := filepath.Join(home, file)
	if _, err := os.Stat(path); err != nil {
		return nil, err
	}
	m, err := openMemoryDB(path)
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("", "mywant-backup-db-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	copyPath := filepath.Join(dir, filepath.Base(file))
	if _, err := m.db.Exec(`VACUUM INTO ?`, copyPath); err != nil {
		return nil, fmt.Errorf("copying the database: %w", err)
	}
	if err := redactDB(copyPath); err != nil {
		return nil, err
	}
	return os.ReadFile(copyPath)
}

// backupDropTables are not carried in a backup: what a device told of itself
// (server/device_log.go), of use only for days.
var backupDropTables = map[string]bool{"device_log": true}

// redactDB empties the secret values in every row of every table of the
// database at path, and compacts it (no emptied value left in a free page).
func redactDB(path string) error {
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	var tables []string
	rs, err := db.Query(`SELECT name FROM sqlite_master WHERE type = 'table'`)
	if err != nil {
		return err
	}
	for rs.Next() {
		var n string
		if rs.Scan(&n) == nil && tableName.MatchString(n) {
			tables = append(tables, n)
		}
	}
	rs.Close()
	kept := tables[:0]
	for _, t := range tables {
		if backupDropTables[t] {
			if _, err := db.Exec(`DROP TABLE ` + t); err != nil {
				return err
			}
			continue
		}
		kept = append(kept, t)
	}
	tables = kept
	for _, t := range tables {
		type fix struct {
			id   string
			data []byte
		}
		var fixes []fix
		rows, err := db.Query(`SELECT id, data FROM ` + t)
		if err != nil {
			return err
		}
		for rows.Next() {
			var id string
			var data []byte
			if err := rows.Scan(&id, &data); err != nil {
				rows.Close()
				return err
			}
			if out, changed := redactJSON(data); changed {
				fixes = append(fixes, fix{id, out})
			}
		}
		rows.Close()
		for _, f := range fixes {
			if _, err := db.Exec(`UPDATE `+t+` SET data = ? WHERE id = ?`, f.data, f.id); err != nil {
				return err
			}
		}
	}
	_, err = db.Exec(`VACUUM`)
	return err
}

// ── backups ─────────────────────────────────────────────────────────────────

var (
	backupMadeMu sync.Mutex
	backupMade   = map[string]func(home string) ([]byte, error){}
)

// RegisterBackupFile: a backup's file at rel (under ~/.mywant) is made by
// make, not read — its keeping moved into a table, the backup's form kept.
func RegisterBackupFile(rel string, make func(home string) ([]byte, error)) {
	backupMadeMu.Lock()
	backupMade[rel] = make
	backupMadeMu.Unlock()
}

func init() { RegisterBackupFile("state.db", BackupStateDB) }

func backupMadeFile(rel string) func(home string) ([]byte, error) {
	backupMadeMu.Lock()
	defer backupMadeMu.Unlock()
	return backupMade[rel]
}

// WALPages checkpoints the database and is how many pages the log held
// before — what was written since the last checkpoint (measuring).
func (t *KeptTable) WALPages() (int, error) {
	var busy, log, done int
	err := t.db.QueryRow(`PRAGMA wal_checkpoint(PASSIVE)`).Scan(&busy, &log, &done)
	return log, err
}
