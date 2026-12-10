package domain

import (
	"regexp"
	"strings"
)

var spotifyPlayPattern = regexp.MustCompile(`^(?:please )?(?:can you |could you |would you )?play (.+?) (?:on|in|using) spotify(?: please)?$`)

// SpotifyPlayQuery recognizes an explicit song request while keeping generic media play commands separate.
func SpotifyPlayQuery(message string) (string, bool) {
	s := strings.ToLower(strings.Join(strings.Fields(strings.TrimSpace(message)), " "))
	m := spotifyPlayPattern.FindStringSubmatch(s)
	if len(m) != 2 || strings.TrimSpace(m[1]) == "" {
		return "", false
	}
	return strings.TrimSpace(m[1]), true
}
