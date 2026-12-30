package mywant

// thing_db.go — a world's things kept in a database of its own.
//
// A world's things were three files in <worlds>/things: <world>.yaml (the
// things), <world>-labels.yaml (where each sits, its groups), <world>-reads.yaml
// (when each was last read). Each change wrote its whole file. They are now the
// tables things, labels and reads of <worlds>/things/<world>.db, a row each,
// written only when it changed. One file a world, as before: a world switched
// is the stores pointed at another file, a world deleted is its file gone.
//
// The stores still go by those file paths (SetPath): WorldThingTable maps one
// to its table, and takes a file found there in — the one from before, or one
// laid out by an import or an adoption — renaming it .imported.

import (
	"path/filepath"
	"strings"
)

// worldThingsDirName is the directory of the worlds' things.
const worldThingsDirName = "things"

// IsWorldThingPath: a path of a world's things, as the stores go by.
func IsWorldThingPath(path string) bool {
	return filepath.Base(filepath.Dir(path)) == worldThingsDirName && strings.HasSuffix(path, ".yaml")
}

func isWorldThingsDB(path string) bool {
	return filepath.Base(filepath.Dir(path)) == worldThingsDirName && strings.HasSuffix(path, ".db")
}

// WorldThingDB is the database and the table of a world's things path:
// <dir>/<w>.yaml → <dir>/<w>.db things, <w>-labels.yaml → labels,
// <w>-reads.yaml → reads.
func WorldThingDB(path string) (db, table string) {
	dir := filepath.Dir(path)
	stem := strings.TrimSuffix(filepath.Base(path), ".yaml")
	table = "things"
	for _, t := range []string{"labels", "reads"} {
		if strings.HasSuffix(stem, "-"+t) {
			stem, table = strings.TrimSuffix(stem, "-"+t), t
			break
		}
	}
	return filepath.Join(dir, stem+".db"), table
}

// WorldThingTable is the table of a world's things path, a file found at the
// path taken in first (rows made what rows says it holds, the file renamed
// .imported).
func WorldThingTable(path string, rows func([]byte) ([]KeptRow, error)) (*KeptTable, error) {
	db, table := WorldThingDB(path)
	m, err := openMemoryDB(db)
	if err != nil {
		return nil, err
	}
	t, err := m.table(table)
	if err != nil {
		return nil, err
	}
	if rows != nil {
		if _, err := t.TakeIn(path, rows); err != nil {
			ErrorLog("[THINGS] taking in %s: %v", path, err)
		}
	}
	return t, nil
}

// WorldHasThings: the world named has things kept, in a database or a file.
func WorldHasThings(dir, name string) bool {
	for _, p := range []string{name + ".db", name + ".yaml", name + "-labels.yaml"} {
		if fileExists(filepath.Join(dir, p)) {
			return true
		}
	}
	return false
}
