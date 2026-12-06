package bridgeapi

import (
	"regexp"
	"strings"
)

var publicID = regexp.MustCompile(`(?i)^(?:[a-f0-9]{32}|[a-f0-9]{8}-[a-f0-9]{4}-4[a-f0-9]{3}-[89ab][a-f0-9]{3}-[a-f0-9]{12})$`)

// ValidPublicRequestID only admits exact opaque formats. Shape cannot prove
// randomness for a client-chosen ID; also reject counters and repeated patterns.
func ValidPublicRequestID(id string) bool {
	if !publicID.MatchString(id) {
		return false
	}
	s := strings.ReplaceAll(strings.ToLower(id), "-", "")
	for period := 1; period <= len(s)/2; period++ {
		if s[period:] == s[:len(s)-period] {
			return false
		}
	}
	var seen [256]int
	distinct := 0
	for i := range s {
		if seen[s[i]] == 0 {
			distinct++
		}
		seen[s[i]]++
		if seen[s[i]] > 12 {
			return false
		}
	}
	return distinct >= 8
}
