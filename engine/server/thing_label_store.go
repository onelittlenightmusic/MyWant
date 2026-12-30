package server

import (
	"encoding/json"
	mywant "mywant/engine/core"
	"mywant/engine/labels"
	"sort"

	"gopkg.in/yaml.v3"
)

// ThingLabelStore gives thing values the labels (metadata) that the thing
// catalog itself can't hold — it is just catalogKey → []value, with no
// per-value slot. Labels are keyed by a value id ("catalogKey::value") and are
// a plain key→value string map, mirroring a want's metadata.labels.
// Constellations ride on top of this via the reserved "constellation/<name>"
// keys (see handlers_constellations.go).
//
// The store itself is the shared labels.FileStore (persisted to
// ~/.mywant/thing-labels.yaml); this type only keeps the names the server has
// always called it by.
type ThingLabelStore struct {
	*labels.FileStore
}

func newThingLabelStore() *ThingLabelStore {
	s := &ThingLabelStore{labels.NewFileStore(thingPath("thing-labels.yaml"))}
	// A world's labels: the labels table of its database (core/thing_db.go).
	s.KeepRowsBy(func(path string) labels.Rows {
		if !mywant.IsWorldThingPath(path) {
			return nil
		}
		return thingLabelRows(path)
	})
	return s
}

// thingLabelRows: a world's labels, a row each value id, its labels as JSON.
type thingLabelRows string

func (p thingLabelRows) table() (*mywant.KeptTable, error) {
	return mywant.WorldThingTable(string(p), func(data []byte) ([]mywant.KeptRow, error) {
		var all map[string]map[string]string
		if err := yaml.Unmarshal(data, &all); err != nil {
			return nil, err
		}
		return labelRows(all)
	})
}

func labelRows(all map[string]map[string]string) ([]mywant.KeptRow, error) {
	ids := make([]string, 0, len(all))
	for id := range all {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	rows := make([]mywant.KeptRow, 0, len(ids))
	for _, id := range ids {
		b, err := json.Marshal(all[id])
		if err != nil {
			return nil, err
		}
		rows = append(rows, mywant.KeptRow{ID: id, Data: b})
	}
	return rows, nil
}

func (p thingLabelRows) Read() (map[string]map[string]string, error) {
	t, err := p.table()
	if err != nil {
		return nil, err
	}
	all := map[string]map[string]string{}
	err = t.Each(func(id string, data []byte) error {
		var l map[string]string
		if json.Unmarshal(data, &l) == nil {
			all[id] = l
		}
		return nil
	})
	return all, err
}

func (p thingLabelRows) Write(all map[string]map[string]string) error {
	t, err := p.table()
	if err != nil {
		return err
	}
	rows, err := labelRows(all)
	if err != nil {
		return err
	}
	return t.SyncSet(rows)
}

// ValuesWithLabel returns the value ids carrying the given label key.
func (m *ThingLabelStore) ValuesWithLabel(key string) []string {
	return m.IDsWithLabel(key)
}
