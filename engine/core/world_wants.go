package mywant

// world_wants.go — a world's wants kept in the world's own database.
//
// A world is <worlds>/<name>.db: its wants (table wants), its things, their
// labels and when each was read (thing_db.go). The open world's wants are
// written there as they change, by the same write that keeps the system's
// wants (IsSystemWant: the robot, a character's chat — on every board) in
// state.db; so a world being left is already up to date, and a world switched
// is the wants stopped, another database opened and its wants started. The
// snapshot that was written whole at each switch (<worlds>/<name>.yaml) is
// taken in at first use and renamed .imported.

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// worldsDirName is the directory of the worlds.
const worldsDirName = "worlds"

// isWorldDB: the database of a world (<worlds>/<name>.db).
func isWorldDB(path string) bool {
	return filepath.Base(filepath.Dir(path)) == worldsDirName && strings.HasSuffix(path, ".db")
}

// WorldDBPath is <worlds>/<name>.db.
func WorldDBPath(worldsDir, name string) string {
	return filepath.Join(worldsDir, name+".db")
}

// worldWantsTable is where the open world's wants go, and whether they are
// kept apart at all (a builder never given a world keeps every want in its
// memory, as before).
func (cb *ChainBuilder) worldWantsTable() (*KeptTable, bool) {
	cb.worldMu.Lock()
	defer cb.worldMu.Unlock()
	return cb.worldWants, cb.worldSplit && cb.memDB != nil
}

// UseWorldWants keeps the open world's wants in the database at path from
// the next write on.
func (cb *ChainBuilder) UseWorldWants(path string) error {
	if cb.memDB == nil {
		return nil // the memory is a file: every want stays in it
	}
	t, err := WorldWantsTable(path)
	if err != nil {
		return err
	}
	cb.worldMu.Lock()
	cb.worldSplit, cb.worldWants = true, t
	cb.worldMu.Unlock()
	return nil
}

// HoldWorldWants writes the open world's wants once more, as they are, and
// then writes them nowhere until UseWorldWants names the next world's
// database — while they are torn down and the next world's started, neither
// world's rows are touched.
func (cb *ChainBuilder) HoldWorldWants() {
	cb.FlushMemory()
	cb.worldMu.Lock()
	if cb.memDB != nil {
		cb.worldSplit = true
	}
	cb.worldWants = nil
	cb.worldMu.Unlock()
}

// FlushMemory writes the wants now, whether or not the save loop would yet.
func (cb *ChainBuilder) FlushMemory() {
	cb.memWriteMu.Lock()
	cb.lastStatsWrite = cb.lastStatsWrite.Add(-statsForceWriteInterval * 2)
	cb.memWriteMu.Unlock()
	cb.writeStatsToMemory()
}

// WorldWantsTable is the wants table of a world's database, the world's
// snapshot from before (<worlds>/<name>.yaml) taken in — its system wants
// left out: those are in state.db.
func WorldWantsTable(path string) (*KeptTable, error) {
	if !isWorldDB(path) {
		return nil, fmt.Errorf("%s is not a world's database", path)
	}
	m, err := openMemoryDB(path)
	if err != nil {
		return nil, err
	}
	t, err := m.table("wants")
	if err != nil {
		return nil, err
	}
	legacy := strings.TrimSuffix(path, ".db") + ".yaml"
	if _, err := t.TakeIn(legacy, func(data []byte) ([]KeptRow, error) {
		wants, err := unmarshalMemory(data, false)
		if err != nil {
			return nil, err
		}
		var kept []*Want
		for _, w := range wants {
			if w != nil && !w.Metadata.IsSystemWant {
				kept = append(kept, w)
			}
		}
		return memoryRows(kept)
	}); err != nil {
		ErrorLog("[WORLDS] taking in %s: %v", legacy, err)
	}
	return t, nil
}

// LoadWorldWants is the wants kept for the world at path.
func LoadWorldWants(path string) ([]*Want, error) {
	t, err := WorldWantsTable(path)
	if err != nil {
		return nil, err
	}
	return wantsOfTable(t)
}

// KeepWorldWants makes the world's wants these, system wants left out (a
// world saved under another name, or imported).
func KeepWorldWants(path string, wants []*Want) error {
	t, err := WorldWantsTable(path)
	if err != nil {
		return err
	}
	// A system want is on every board, kept in state.db, never a world's.
	var own []*Want
	for _, w := range wants {
		if w != nil && !w.Metadata.IsSystemWant {
			own = append(own, w)
		}
	}
	rows, err := memoryRows(own)
	if err != nil {
		return err
	}
	return t.Sync(rows)
}

// WorldWantCount is how many wants the world at path keeps (no want read).
func WorldWantCount(path string) int {
	t, err := WorldWantsTable(path)
	if err != nil {
		return 0
	}
	return t.Len()
}

// WorldModified is when the world's database was last written.
func WorldModified(path string) (mod int64) {
	for _, p := range []string{path, path + "-wal"} {
		if fi, err := os.Stat(p); err == nil && fi.ModTime().Unix() > mod {
			mod = fi.ModTime().Unix()
		}
	}
	return mod
}

// memoryRows are wants as the rows of a wants table (each its JSON).
func memoryRows(wants []*Want) ([]KeptRow, error) {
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
}

// wantsOfTable is the wants a wants table holds.
func wantsOfTable(t *KeptTable) ([]*Want, error) {
	data, err := t.JSONList()
	if err != nil {
		return nil, err
	}
	return unmarshalMemory(data, true)
}

// Len is how many rows there are.
func (t *KeptTable) Len() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.rows)
}

// KeepsWorldWants: the open world's wants are kept apart, in its database.
func (cb *ChainBuilder) KeepsWorldWants() bool {
	_, split := cb.worldWantsTable()
	return split
}
