package mywant

import (
	"slices"
	"log"
	"mywant/engine/safefile"
	"path/filepath"
	"sync"
)

// What this install knows about the browsers connecting to it, in a file of its own beside
// characters.yaml: a fact about this machine, not a world (a world's GUI snapshot would put it back).
// The live roster stays in gui_state, kept out of world snapshots (guiStateVolatileKeys).
type DeviceSettings struct {
	// BrowserDevices are the browsers (and apps) that take browser-run work.
	// Any of them takes the next errand as it asks for one — no order, no
	// one in charge — so one that has stopped asking (an app with its window
	// shut, a Chrome closed) leaves the work to the others instead of holding
	// it. Empty means any browser that asks, as before there was a choice.
	BrowserDevices []string `yaml:"browserDevices,omitempty" json:"browserDevices"`
	// HomeBrowserDevice is a single pinned browser, as an older file has it.
	// Read from that file and moved into BrowserDevices (load); never
	// written again.
	HomeBrowserDevice string `yaml:"homeBrowserDevice,omitempty" json:"-"`
	// ActiveLocationDevice is the browser currently sending geolocation.
	ActiveLocationDevice string `yaml:"activeLocationDevice,omitempty" json:"activeLocationDevice,omitempty"`
	// LocationWantID is the want those geolocation updates are written to.
	LocationWantID string `yaml:"locationWantId,omitempty" json:"locationWantId,omitempty"`
	// NoticesOff are the devices that do not show a want's notices (its
	// spec.voice.notify) as their notifications; every other device does.
	NoticesOff []string `yaml:"noticesOff,omitempty" json:"noticesOff,omitempty"`
}

// The gui_state keys these settings are mirrored under, so that the one place
// they are named is shared by everything that has to know: the PUT handler that
// routes them here, the read overlay that puts them back, and the volatile-key
// set that keeps world snapshots from carrying them.
const (
	// DeviceKeyHome: the one pinned browser of before BrowserDevices — still
	// mirrored (the first of them) for a client that reads only it, and taken
	// from one that writes only it.
	DeviceKeyHome           = "homeBrowserDevice"
	DeviceKeyBrowserDevices = "browserDevices"
	DeviceKeyActiveLocation = "activeLocationDevice"
	DeviceKeyLocationWant   = "locationWantId"
	DeviceKeyNoticesOff     = "noticesOff"
	// DeviceKeyRoster is the live list of connected browsers. Not stored here
	// (see the note above) — named only so it can be excluded from world
	// snapshots with the rest.
	DeviceKeyRoster = "devices"
)

// DeviceGUIStateKeys are every gui_state key that is about devices rather than
// about a board.
var DeviceGUIStateKeys = []string{
	DeviceKeyHome, DeviceKeyBrowserDevices, DeviceKeyActiveLocation, DeviceKeyLocationWant, DeviceKeyNoticesOff, DeviceKeyRoster,
}

type deviceManager struct {
	mu       sync.RWMutex
	settings DeviceSettings
	file     safefile.Kept
}

var (
	globalDeviceStore *deviceManager
	deviceStoreOnce   sync.Once
)

// NewDeviceStoreAt opens a device store on an explicit path.
//
// The process uses the one from GetDeviceStore; this exists so a test can have
// its own file instead of writing on the machine it is running on — the store's
// whole point is that it persists, which makes a shared singleton the one thing
// a test must not reach for.
func NewDeviceStoreAt(path string) *deviceManager {
	m := &deviceManager{file: safefile.Kept{Path: path}}
	m.load()
	return m
}

// GetDeviceStore returns the process-wide device settings store, loading
// ~/.mywant/devices.yaml on first use.
func GetDeviceStore() *deviceManager {
	deviceStoreOnce.Do(func() {
		m := &deviceManager{file: safefile.Kept{Path: filepath.Join(MyWantHomeDir(), "devices.yaml")}}
		m.load()
		globalDeviceStore = m
	})
	return globalDeviceStore
}

func (m *deviceManager) load() {
	var s DeviceSettings
	if !m.file.Load(&s) {
		return
	}
	m.settings = s
	if s.HomeBrowserDevice != "" {
		m.settings.BrowserDevices = uniqueIDs(append(m.settings.BrowserDevices, s.HomeBrowserDevice))
		m.settings.HomeBrowserDevice = ""
		m.save()
	}
	log.Printf("[DeviceStore] Loaded device settings from %s (browser work=%v location=%q)",
		m.file.Path, m.settings.BrowserDevices, s.ActiveLocationDevice)
}

// save writes only when the bytes would differ — same guard character_store
// uses, and it matters more here: the GUI pushes device state on a heartbeat,
// so most calls have nothing to say.
func (m *deviceManager) save() { m.file.Save(&m.settings) }

// Settings returns a copy of the current device settings.
func (m *deviceManager) Settings() DeviceSettings {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s := m.settings
	s.NoticesOff = append([]string(nil), m.settings.NoticesOff...)
	s.BrowserDevices = append([]string{}, m.settings.BrowserDevices...)
	return s
}

// uniqueIDs drops empty and repeated ids, keeping the first of each.
func uniqueIDs(ids []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, id := range ids {
		if id != "" && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

// SetBrowserDevices says which devices take browser work, the list as a whole.
func (m *deviceManager) SetBrowserDevices(ids []string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.settings.BrowserDevices = uniqueIDs(ids)
	m.save()
}

// TakesBrowserWork is whether a device may be handed browser work: it is one
// of BrowserDevices, or none are named.
func (m *deviceManager) TakesBrowserWork(id string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if len(m.settings.BrowserDevices) == 0 {
		return true
	}
	for _, d := range m.settings.BrowserDevices {
		if d == id {
			return true
		}
	}
	return false
}

// SetNoticesOff says which devices do not show notices, the list as a whole.
func (m *deviceManager) SetNoticesOff(ids []string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.settings.NoticesOff = uniqueIDs(ids)
	m.save()
}

// ShowsNotices is whether a device shows a want's notices.
func (m *deviceManager) ShowsNotices(id string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, off := range m.settings.NoticesOff {
		if off == id {
			return false
		}
	}
	return true
}

// Home is the first of BrowserDevices, or "" — what a client that knows only
// the one pinned browser is shown.
func (m *deviceManager) Home() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if len(m.settings.BrowserDevices) == 0 {
		return ""
	}
	return m.settings.BrowserDevices[0]
}

// ApplyGUIUpdates takes whichever device settings appear in a PUT /gui/state
// body and persists them. Keys that are absent are left alone: the GUI sends
// one key at a time, and a missing key is not an empty one.
//
// An EMPTY value is kept, not ignored: "" is how the GUI unpins a device, and
// dropping it would make unpinning impossible.
func (m *deviceManager) ApplyGUIUpdates(updates map[string]any) {
	m.mu.Lock()
	defer m.mu.Unlock()
	changed := false
	// The one pinned browser, from a client of before: that one alone ("" none).
	if v, ok := updates[DeviceKeyHome]; ok {
		s, _ := v.(string)
		m.settings.BrowserDevices = uniqueIDs([]string{s})
		changed = true
	}
	for key, dst := range map[string]*string{
		DeviceKeyActiveLocation: &m.settings.ActiveLocationDevice,
		DeviceKeyLocationWant:   &m.settings.LocationWantID,
	} {
		v, ok := updates[key]
		if !ok {
			continue
		}
		s, _ := v.(string) // a null clears it, same as ""
		if *dst != s {
			*dst = s
			changed = true
		}
	}
	if changed {
		m.save()
	}
}

// AdoptLegacy takes these values from config.yaml, for an install that has
// them there. Only fills what
// is still empty, so it can run on every startup without ever undoing a
// setting made since.
func (m *deviceManager) AdoptLegacy(activeLocationDevice, locationWantID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	changed := false
	if m.settings.ActiveLocationDevice == "" && activeLocationDevice != "" {
		m.settings.ActiveLocationDevice = activeLocationDevice
		changed = true
	}
	if m.settings.LocationWantID == "" && locationWantID != "" {
		m.settings.LocationWantID = locationWantID
		changed = true
	}
	if changed {
		log.Printf("[DeviceStore] Adopted device settings from config.yaml")
		m.save()
	}
}

// AdoptHome takes a home pinned before this file existed, out of wherever it
// was last stored (the gui_state want). Same "only if still empty" rule as
// AdoptLegacy, and the reason it is separate: home never had a config.yaml
// copy, so its only prior home is the want's own state.
func (m *deviceManager) AdoptHome(home string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.settings.BrowserDevices) > 0 || home == "" {
		return
	}
	m.settings.BrowserDevices = []string{home}
	log.Printf("[DeviceStore] Adopted pinned browser %q from gui_state", home)
	m.save()
}

// RenameDevice puts device to wherever the settings name device from.
func (m *deviceManager) RenameDevice(from, to string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	swap := func(ids []string) ([]string, bool) {
		if !slices.Contains(ids, from) {
			return ids, false
		}
		var out []string
		for _, d := range ids {
			if d == from {
				d = to
			}
			if !slices.Contains(out, d) {
				out = append(out, d)
			}
		}
		return out, true
	}
	var a, b bool
	m.settings.BrowserDevices, a = swap(m.settings.BrowserDevices)
	m.settings.NoticesOff, b = swap(m.settings.NoticesOff)
	c := m.settings.ActiveLocationDevice == from
	if c {
		m.settings.ActiveLocationDevice = to
	}
	if a || b || c {
		m.save()
	}
	return a || b || c
}
