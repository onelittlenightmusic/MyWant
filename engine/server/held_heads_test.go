package server

import (
	"encoding/json"
	"testing"
)

func TestWithHeldHeads(t *testing.T) {
	in := json.RawMessage(`{"items":[{"state":"s"}],"heads":{"q":{"w":[1,2,3]}}}`)
	v := headsVersion(json.RawMessage(`{"q":{"w":[1,2,3]}}`))
	read := func(c modelClaim) map[string]json.RawMessage {
		var m map[string]json.RawMessage
		if err := json.Unmarshal(c.Input, &m); err != nil {
			t.Fatal(err)
		}
		return m
	}

	// A worker holding nothing: the heads, and their name.
	got := read(withHeldHeads(modelClaim{Op: modelOpDecide, Input: in}, ""))
	if _, ok := got["heads"]; !ok {
		t.Fatal("heads left out for a worker that holds none")
	}
	if string(got["heads_version"]) != `"`+v+`"` {
		t.Fatalf("heads_version = %s, want %q", got["heads_version"], v)
	}

	// Holding these: left out.
	got = read(withHeldHeads(modelClaim{Op: modelOpDecide, Input: in}, v))
	if _, ok := got["heads"]; ok {
		t.Fatal("heads sent to a worker that holds them")
	}
	if _, ok := got["items"]; !ok {
		t.Fatal("items lost")
	}

	// Holding others: sent.
	got = read(withHeldHeads(modelClaim{Op: modelOpDecide, Input: in}, "other"))
	if _, ok := got["heads"]; !ok {
		t.Fatal("heads left out for a worker holding older ones")
	}

	// Not a decision: as it was.
	gen := json.RawMessage(`{"prompt":"p"}`)
	if c := withHeldHeads(modelClaim{Op: modelOpGenerate, Input: gen}, v); string(c.Input) != string(gen) {
		t.Fatalf("generate changed: %s", c.Input)
	}
}
