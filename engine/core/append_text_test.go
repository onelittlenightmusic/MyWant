package mywant

import "testing"

func TestAppendTextWritesALineOfItsOwnIntoADeclaredString(t *testing.T) {
	w := &Want{Metadata: Metadata{ID: "n1", Name: "note", Type: "note"}}
	w.WantTypeDefinition = &WantTypeDefinition{}
	w.WantTypeDefinition.State = append(w.WantTypeDefinition.State, StateDef{Name: "content", Type: "string"})
	if !AppendText(w, "content", "first") {
		t.Fatal("did not write into an empty content")
	}
	if !AppendText(w, "content", "  second  ") {
		t.Fatal("did not write the second line")
	}
	if got, _ := w.GetStateString("content", ""); got != "first\nsecond" {
		t.Fatalf("content = %q", got)
	}
	if AppendText(w, "elsewhere", "x") {
		t.Fatal("wrote into a field its type does not declare")
	}
	if AppendText(w, "content", "   ") {
		t.Fatal("wrote nothing as a line")
	}
}

func TestAppendItemPutsItOnADeclaredList(t *testing.T) {
	w := &Want{Metadata: Metadata{ID: "c1", Name: "list", Type: "checklist"}}
	w.WantTypeDefinition = &WantTypeDefinition{}
	w.WantTypeDefinition.State = append(w.WantTypeDefinition.State, StateDef{Name: "items", Type: "array"})
	if !AppendItem(w, "items", map[string]any{"text": "牛乳"}) || !AppendItem(w, "items", map[string]any{"text": "卵"}) {
		t.Fatal("did not put items on the list")
	}
	list, _ := w.getState("items")
	if items, _ := list.([]any); len(items) != 2 {
		t.Fatalf("items = %v", list)
	}
	if AppendItem(w, "content", "x") {
		t.Fatal("put an item on a field its type does not declare a list")
	}
}
