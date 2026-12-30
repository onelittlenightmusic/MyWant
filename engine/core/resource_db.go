package mywant

import "path/filepath"

// The kinds that change seldom — agents, capabilities, characters, their
// skills, the person's own want types and recipes, plans, acts — are kept in
// their own database, resources.db, beside state.db: the wants change many
// times a minute, these a few times a day, and neither waits on the other's
// writes. The same tables as state.db's (memory_db.go: one row a thing, its
// bytes, written only when they change).
//
// Only what the person made or changed is kept here. What came with the
// server stays in the binary, and what a custom brought stays in its git
// checkout (custom update replaces it); a row here lies over both.

// ResourcesDBFile is the database's name in ~/.mywant.
const ResourcesDBFile = "resources.db"

// ResourceStore is ~/.mywant/resources.db.
func ResourceStore() (*memoryDB, error) {
	return openMemoryDB(filepath.Join(MyWantHomeDir(), ResourcesDBFile))
}

// ResourceTable is resources.db's table of that name, made if not there.
func ResourceTable(name string) (*KeptTable, error) {
	m, err := ResourceStore()
	if err != nil {
		return nil, err
	}
	return m.table(name)
}

// ResourceTableIn is the table of resources.db in dir: beside the file a
// store kept before (so a store made on a test's own directory stays there).
func ResourceTableIn(dir, name string) (*KeptTable, error) {
	m, err := openMemoryDB(filepath.Join(dir, ResourcesDBFile))
	if err != nil {
		return nil, err
	}
	return m.table(name)
}

func init() {
	RegisterBackupFile(ResourcesDBFile, func(home string) ([]byte, error) { return backupDB(home, ResourcesDBFile) })
}
