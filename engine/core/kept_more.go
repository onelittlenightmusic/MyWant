package mywant

// kept_more.go — what a log of rows needs beyond KeptTable's basics: rows
// added in one go, the IDs under a prefix, and the rows under it read in
// order (a character's turns in a context: want-contexts, server/
// want_context_contexts.go).

import (
	"crypto/sha256"
	"path/filepath"
	"sort"
	"strings"
)

// StateTableIn is the table of that name in dir/state.db (the home's, or a
// test's own) — for what changes with use.
func StateTableIn(dir, name string) (*KeptTable, error) {
	m, err := openMemoryDB(filepath.Join(dir, "state.db"))
	if err != nil {
		return nil, err
	}
	return m.table(name)
}

// PutMany writes these rows in one go: each changed or new one (a new one
// placed last, in the order given).
func (t *KeptTable) PutMany(rows []KeptRow) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	next := t.last + 1
	seen := map[string]bool{}
	var changes []keptChange
	for _, r := range rows {
		if seen[r.ID] {
			continue
		}
		seen[r.ID] = true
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
	if err := t.apply(changes, nil); err != nil {
		return err
	}
	t.last = max(t.last, next-1)
	return nil
}

// IDsWithPrefix are the IDs that begin with prefix, in order (no row read).
func (t *KeptTable) IDsWithPrefix(prefix string) []string {
	t.mu.Lock()
	type idOrd struct {
		id  string
		ord int
	}
	var out []idOrd
	for id, r := range t.rows {
		if strings.HasPrefix(id, prefix) {
			out = append(out, idOrd{id, r.ord})
		}
	}
	t.mu.Unlock()
	sort.Slice(out, func(i, j int) bool {
		if out[i].ord != out[j].ord {
			return out[i].ord < out[j].ord
		}
		return out[i].id < out[j].id
	})
	ids := make([]string, len(out))
	for i, r := range out {
		ids[i] = r.id
	}
	return ids
}

// EachWithPrefix calls fn with each row whose ID begins with prefix, in
// order (read whole first, as Each).
func (t *KeptTable) EachWithPrefix(prefix string, fn func(id string, data []byte) error) error {
	type row struct {
		id   string
		data []byte
	}
	var rows []row
	rs, err := t.db.Query(`SELECT id, data FROM `+t.name+` WHERE substr(id, 1, ?) = ? ORDER BY ord, id`, len(prefix), prefix)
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

// CompactStateDB gives back to the disk the room rows let go of left free in
// dir/state.db — SQLite reuses it but never shrinks the file — once it is
// both more than minFree bytes and a quarter of the file. VACUUM rewrites the
// file (a 17MB one in about a tenth of a second), holding the one connection
// meanwhile; asked once an hour, it rarely has to. The bytes given back.
func CompactStateDB(dir string, minFree int64) (int64, error) {
	m, err := openMemoryDB(filepath.Join(dir, "state.db"))
	if err != nil {
		return 0, err
	}
	var free, pages, size int64
	if err := m.db.QueryRow(`PRAGMA freelist_count`).Scan(&free); err != nil {
		return 0, err
	}
	if err := m.db.QueryRow(`PRAGMA page_count`).Scan(&pages); err != nil {
		return 0, err
	}
	if err := m.db.QueryRow(`PRAGMA page_size`).Scan(&size); err != nil {
		return 0, err
	}
	if free*size < minFree || free*4 < pages {
		return 0, nil
	}
	if _, err := m.db.Exec(`VACUUM`); err != nil {
		return 0, err
	}
	_, _ = m.db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
	return free * size, nil
}
