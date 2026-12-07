package testkit

import "strings"

// PaddedJSON is the JSON object obj padded with spaces to exactly size
// bytes: a body at or over a size cap that still parses.
func PaddedJSON(obj string, size int) string {
	if len(obj) >= size {
		return obj
	}
	return obj + strings.Repeat(" ", size-len(obj))
}
