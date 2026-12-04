package manager

// poll.go holds the id helpers shared by the event projection.
//

// parseNumericID reads a decimal id, returning 0 for uid forms.
func parseNumericID(s string) int64 {
	if s == "" {
		return 0
	}
	var v int64
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0
		}
		v = v*10 + int64(s[i]-'0')
	}
	return v
}
