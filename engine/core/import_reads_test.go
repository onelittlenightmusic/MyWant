package mywant

import "testing"

func TestImportsRead(t *testing.T) {
	key := "test:import_reads/output"
	w := &Want{Metadata: Metadata{Name: "reader"}, Spec: WantSpec{Imports: map[string]string{key: "input"}}}

	if got := w.ImportsRead()[key]; !got {
		t.Fatalf("a value unchanged since the start counts as read, got %v", got)
	}
	bumpGlobalKeySeq(key) // the provider hands on a new value
	if w.ImportsRead()[key] {
		t.Fatal("a new value is waiting, not read")
	}
	w.GetAllState() // an API showing the want reads nothing for it
	if w.ImportsRead()[key] {
		t.Fatal("GetAllState must not count as the want reading")
	}
	w.getState("input") // the want's own getter
	if !w.ImportsRead()[key] {
		t.Fatal("read through getState")
	}
	bumpGlobalKeySeq(key)
	w.noteImportReads() // a script handed its parameters
	if !w.ImportsRead()[key] {
		t.Fatal("read when handed to a script")
	}
	if got := (&Want{}).ImportsRead(); got != nil {
		t.Fatalf("no imports, nothing to say: %v", got)
	}
}
