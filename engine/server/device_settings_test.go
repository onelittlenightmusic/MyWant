package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	mywant "mywant/engine/core"
)

// A world must not be able to carry device settings, in either direction.
//
// This is the whole of the bug that moved these out of gui_state: a world's GUI
// state is written when the world is left and replayed over the live state when
// it is entered, so a pinned browser kept reverting to whichever one had been
// pinned the last time that board was left. Being in this set is what stops
// both the export and the replay.
func TestDeviceKeysAreNotWorldState(t *testing.T) {
	for _, k := range mywant.DeviceGUIStateKeys {
		if !guiStateVolatileKeys[k] {
			t.Errorf("device key %q is missing from guiStateVolatileKeys: a world switch would replay it", k)
		}
	}
	// The roster is in that list for a different reason than the settings —
	// presence, not configuration — so guard that it is actually named.
	if !guiStateVolatileKeys["devices"] || !guiStateVolatileKeys["homeBrowserDevice"] {
		t.Error("expected both the roster and the pinned browser to be excluded")
	}
}

// The one pinned browser of an older client still works: that one alone takes
// browser work, and "" leaves it to any.
func TestApplyGUIUpdatesHomeIsOneBrowser(t *testing.T) {
	// Its own file: the store persists by design, so reaching for the process
	// singleton would mean a test rewriting the machine's real settings.
	store := mywant.NewDeviceStoreAt(filepath.Join(t.TempDir(), "devices.yaml"))

	store.ApplyGUIUpdates(map[string]any{mywant.DeviceKeyHome: "dev-1"})
	if got := store.Home(); got != "dev-1" {
		t.Fatalf("home = %q, want dev-1", got)
	}
	// A key that is absent is left alone; only what was sent changes.
	store.ApplyGUIUpdates(map[string]any{mywant.DeviceKeyActiveLocation: "dev-2"})
	if got := store.Home(); got != "dev-1" {
		t.Errorf("home = %q after an unrelated update, want dev-1", got)
	}
	if store.TakesBrowserWork("dev-2") {
		t.Error("dev-2 takes browser work while only dev-1 is named")
	}
	store.ApplyGUIUpdates(map[string]any{mywant.DeviceKeyHome: ""})
	if got := store.Home(); got != "" {
		t.Errorf("home = %q after unpinning, want empty", got)
	}
	if !store.TakesBrowserWork("dev-2") {
		t.Error("with none named, any device takes browser work")
	}
}

// Several devices take browser work, none before another; and a file from
// before, with its one homeBrowserDevice, is read as that one among them.
func TestBrowserDevicesAreMany(t *testing.T) {
	path := filepath.Join(t.TempDir(), "devices.yaml")
	if err := os.WriteFile(path, []byte("homeBrowserDevice: mac\n"), 0644); err != nil {
		t.Fatal(err)
	}
	store := mywant.NewDeviceStoreAt(path)
	if got := store.Settings().BrowserDevices; len(got) != 1 || got[0] != "mac" {
		t.Fatalf("browser devices = %v, want [mac] from the old file", got)
	}
	store.SetBrowserDevices([]string{"mac", "chrome", "mac", ""})
	for _, d := range []string{"mac", "chrome"} {
		if !store.TakesBrowserWork(d) {
			t.Errorf("%s does not take browser work", d)
		}
	}
	if store.TakesBrowserWork("phone") {
		t.Error("phone takes browser work, unnamed")
	}
	// Kept as a list, and the old key not written back.
	again := mywant.NewDeviceStoreAt(path)
	if got := again.Settings().BrowserDevices; len(got) != 2 {
		t.Errorf("reloaded browser devices = %v, want [mac chrome]", got)
	}
	data, _ := os.ReadFile(path)
	if strings.Contains(string(data), "homeBrowserDevice") {
		t.Errorf("the old key is written back:\n%s", data)
	}
}
