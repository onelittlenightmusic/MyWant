package mywant

import "testing"

// The specs documents are read by are themselves right: a slip in one would
// have no want type load.
func TestSpecsAreValid(t *testing.T) {
	for _, spec := range []string{"spec/want-type-spec.yaml", "spec/character-spec.yaml"} {
		if _, err := loadOpenAPISpec(spec); err != nil {
			t.Errorf("%s: %v", spec, err)
		}
	}
}
