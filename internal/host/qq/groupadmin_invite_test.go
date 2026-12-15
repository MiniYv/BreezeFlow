package qq

import "testing"

// TestGroupRequestKindMapping pins OneBot request kinds to kernel notice types.
func TestGroupRequestKindMapping(t *testing.T) {
	cases := []struct {
		reqType, subType, notify string
		ok                       bool
	}{
		{"invite", "invite", "1", true},
		{"invite", "", "1", true},
		{"", "invite", "1", true},
		{"add", "add", "7", true},
		{"add", "approve", "7", true},
		{"", "", "1", true},
		{"invite", "invite", "7", false},
		{"add", "add", "1", false},
		{"bogus", "add", "7", false},
		{"add", "bogus", "7", false},
	}
	for _, c := range cases {
		err := checkGroupRequestKind(c.reqType, c.subType, c.notify)
		if c.ok && err != nil {
			t.Errorf("kind %q/%q notify %q rejected: %v", c.reqType, c.subType, c.notify, err)
		}
		if !c.ok && err == nil {
			t.Errorf("kind %q/%q notify %q accepted unexpectedly", c.reqType, c.subType, c.notify)
		}
	}
}
