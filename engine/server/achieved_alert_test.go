package server

import (
	"path/filepath"
	"testing"

	mywant "mywant/engine/core"
)

// A wall is achieved from the start, so at every start of the server: its type
// says that is no news (label notification: "false"), and none is told. A type
// without the label still tells.
func TestAchievedAlertOnlyFromTypesWithNews(t *testing.T) {
	loader := mywant.NewWantTypeLoader(filepath.Join("..", "bundled", "want_types"))
	if err := loader.LoadAllWantTypes(); err != nil {
		t.Fatal(err)
	}
	had := mywant.OnWantAchieved
	t.Cleanup(func() { mywant.OnWantAchieved = had })
	s := &Server{
		wantTypeLoader: loader,
		notifications:  &NotificationStore{path: filepath.Join(t.TempDir(), "notifications.yaml")},
	}
	s.RegisterAchievementCallback()

	for typ, want := range map[string]int{"wall": 0, "window": 0, "door": 1} {
		if loader.GetDefinition(typ) == nil {
			t.Fatalf("no bundled type %s", typ)
		}
		w := &mywant.Want{Metadata: mywant.Metadata{ID: "want-" + typ, Name: typ + "-1", Type: typ}}
		mywant.OnWantAchieved(w)
		if got, _ := s.notifications.ForWant(w.Metadata.ID, 0); len(got) != want {
			t.Errorf("%s achieved: %d alerts, want %d", typ, len(got), want)
		}
	}
}
