package server

import (
	"os"
	"path/filepath"
	"testing"

	mywant "mywant/engine/core"
)

// A custom's datatypes.yaml adds the kinds it brings, with the custom: there
// after it is installed, gone after it is removed. It does not recolour a
// kind already there; the user's own file still does.
func TestCustomBringsItsDataTypes(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Cleanup(func() { reloadDataTypes() })

	write := func(path, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(mywant.CustomStorePath("body"), "datatypes.yaml"),
		"food: { icon: Soup, color: \"#b8862c\", base_type: string }\n"+
			"city: { key: cities, icon: Skull, base_type: string }\n")
	reg := &mywant.CustomRegistry{Customs: []mywant.CustomRecord{{Name: "body", Source: "local"}}}
	if err := mywant.SaveCustomRegistry(reg); err != nil {
		t.Fatal(err)
	}

	r := reloadDataTypes()
	food, ok := dataTypes()["food"]
	if !ok || food.Key != "foods" || food.Icon != "Soup" {
		t.Fatalf("food from the custom: %+v %v", food, ok)
	}
	if dataTypes()["city"].Icon == "Skull" {
		t.Fatal("a custom recoloured a built-in kind")
	}
	if r.customs["body"] != 1 || len(r.warnings) != 1 {
		t.Fatalf("report: %+v", r)
	}

	write(filepath.Join(home, ".mywant", "datatypes.yaml"), "food: { icon: Apple, base_type: string }\n")
	reloadDataTypes()
	if dataTypes()["food"].Icon != "Apple" {
		t.Fatal("the user's file did not win over the custom's")
	}

	_ = os.Remove(filepath.Join(home, ".mywant", "datatypes.yaml"))
	if err := mywant.SaveCustomRegistry(&mywant.CustomRegistry{}); err != nil {
		t.Fatal(err)
	}
	reloadDataTypes()
	if _, ok := dataTypes()["food"]; ok {
		t.Fatal("food stayed after its custom was removed")
	}
}
