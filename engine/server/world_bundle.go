package server

import (
	"mywant/engine/safefile"
	"os"

	mywant "mywant/engine/core"

	"gopkg.in/yaml.v3"
)

// ── A world, as one document ──
// On disk a world is several files; export folds them into one document and import unfolds it.

const worldBundleVersion = 1

// worldBundle is that document. Field names are the ones already used on the
// wire and on disk, so a bundle can be read by eye.
type worldBundle struct {
	Version     int                          `yaml:"version"`
	Wants       []*mywant.Want               `yaml:"wants"`
	Things      []ThingEntry                 `yaml:"things,omitempty"`
	ThingLabels map[string]map[string]string `yaml:"thing_labels,omitempty"`
	// Where the characters were standing, and the rest of what the GUI keeps
	// per board. Optional: a bundle written before this existed simply has
	// none, and is still a whole world.
	GUIState map[string]any `yaml:"gui_state,omitempty"`
}

// readWorldBundle gathers a world off disk into one document.
//
// Only the wants are required: a world with nothing in it yet is still a world,
// and a missing things file means exactly that rather than an error.
func readWorldBundle(dir, name string) (*worldBundle, error) {
	if !worldExists(dir, name) {
		return nil, os.ErrNotExist
	}
	// Its wants, kept in its database (core/world_wants.go).
	wants, err := mywant.LoadWorldWants(mywant.WorldDBPath(dir, name))
	if err != nil {
		return nil, err
	}

	bundle := &worldBundle{Version: worldBundleVersion, Wants: wants}

	// Its things, kept in its database (core/thing_db.go).
	if things, err := readThingTable(worldThingsPath(dir, name)); err == nil {
		bundle.Things = things
	}
	if labels, err := thingLabelRows(worldThingLabelsPath(dir, name)).Read(); err == nil && len(labels) > 0 {
		bundle.ThingLabels = labels
	}
	bundle.GUIState = readWorldGUIState(dir, name)
	return bundle, nil
}

// parseWorldUpload reads a bundle (a mapping) or the older bare list of wants; `bundled` says which, as a bare
// list says nothing about things and must not replace them.
func parseWorldUpload(data []byte) (bundle *worldBundle, bundled bool, err error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, false, err
	}
	// An empty document unmarshals to a zero Node with no content.
	kind := yaml.Kind(0)
	if len(doc.Content) > 0 {
		kind = doc.Content[0].Kind
	}

	if kind == yaml.MappingNode {
		var b worldBundle
		if err := yaml.Unmarshal(data, &b); err != nil {
			return nil, false, err
		}
		return &b, true, nil
	}

	var wants []*mywant.Want
	if err := yaml.Unmarshal(data, &wants); err != nil {
		return nil, false, err
	}
	return &worldBundle{Version: worldBundleVersion, Wants: wants}, false, nil
}

// writeWorldBundle lays a bundle back out as the files a world is made of.
//
// The things are written only for an upload that was a bundle. A bare wants
// list is silent about them, and silence is not the same as "this world has
// none" — overwriting a world with a wants-only file leaves its things where
// they were. A bundle that carries none, on the other hand, is saying so, and
// the files are cleared to match.
func writeWorldBundle(dir, name string, b *worldBundle, bundled bool) error {
	if err := mywant.KeepWorldWants(mywant.WorldDBPath(dir, name), b.Wants); err != nil {
		return err
	}
	if !bundled {
		return nil
	}

	if err := writeThingTable(worldThingsPath(dir, name), b.Things); err != nil {
		return err
	}
	labels := b.ThingLabels
	if labels == nil {
		labels = map[string]map[string]string{}
	}
	if err := (thingLabelRows(worldThingLabelsPath(dir, name))).Write(labels); err != nil {
		return err
	}

	// Unlike the things, an absent gui_state is left absent rather than
	// written empty: a bundle carrying none is a world nobody has stood on
	// yet, and clearing the file would be claiming the opposite.
	if len(b.GUIState) == 0 {
		return nil
	}
	return safefile.WriteYAML(worldGUIStatePath(dir, name), b.GUIState)
}
