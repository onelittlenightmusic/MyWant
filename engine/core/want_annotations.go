package mywant

import "strings"

// A want's annotations (want-spec Metadata) are what is said of it that
// chooses nothing — kept apart from its labels, which a using selector, a
// filter or the robot's aliases choose it by. These keys are annotations:
//
//	mywant.io/canvas*              where it stands on the board (x, y, rotation,
//	                               length, size, near, hidden, …)
//	mywant.io/created-at           when it was made
//	mywant.io/archived-status      the status it was put away in
//	mywant.io/art                  its picture
//
// They were labels once: a want saved with them so has them moved where they
// are kept now as it is loaded (MoveAnnotations).

// IsAnnotationKey says whether a key is kept as an annotation.
func IsAnnotationKey(k string) bool {
	switch k {
	case "mywant.io/created-at", "mywant.io/archived-status", "mywant.io/art":
		return true
	}
	return strings.HasPrefix(k, "mywant.io/canvas")
}

// MoveAnnotations moves the annotations a saved want's labels carry to its
// annotations.
func MoveAnnotations(m *Metadata) {
	for k, v := range m.Labels {
		if !IsAnnotationKey(k) {
			continue
		}
		if m.Annotations == nil {
			m.Annotations = map[string]string{}
		}
		m.Annotations[k] = v
		delete(m.Labels, k)
	}
}
