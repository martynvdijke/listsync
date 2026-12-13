package secret

import "strings"

// Mask renders a secret for display: "" for empty, all '*' when the value has
// at most 4 runes, otherwise '*'*(n-4) followed by the last 4 runes.
//
// Rune-based, matching Python's len()/slicing on str, so non-ASCII secrets mask
// identically.
func Mask(value string) string {
	if value == "" {
		return ""
	}
	runes := []rune(value)
	if len(runes) <= 4 {
		return strings.Repeat("*", len(runes))
	}
	return strings.Repeat("*", len(runes)-4) + string(runes[len(runes)-4:])
}

// IsMasked reports whether a submitted value is a display placeholder:
// non-empty, at least 4 bytes long and starting with "****".
func IsMasked(value string) bool {
	if value == "" || len(value) < 4 {
		return false
	}
	return strings.HasPrefix(value, "****")
}
