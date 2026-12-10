package agent

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
)

var linkedinScrollVerb = regexp.MustCompile(`\b(scroll|scrolling|browse|browsing|scan)\b`)
var linkedinMinutes = regexp.MustCompile(`\b([0-9]{1,2})\s*(minutes?|mins?)\b`)
var linkedinNegation = regexp.MustCompile(`\b(don't|do not|never|shouldn't|should not|stop)\b`)
var linkedinQuestion = regexp.MustCompile(`\b(how|what|why|when|where)\b`)
var linkedinDeferred = regexp.MustCompile(`\b(schedule|scheduled|daily|every day|remind|reminder|tomorrow|later)\b`)

// LinkedInScanRequest identifies a clear, affirmative request to browse the signed-in LinkedIn feed.
// It lets the chat handler route the request past generic brain work and inference selection.
func LinkedInScanRequest(message string) bool {
	_, ok := linkedinScanIntent(message)
	return ok
}

func linkedinScanIntent(message string) (json.RawMessage, bool) {
	normalized := strings.ToLower(strings.TrimSpace(message))
	if !strings.Contains(normalized, "linkedin") || !linkedinScrollVerb.MatchString(normalized) {
		return nil, false
	}
	if linkedinDeferred.MatchString(normalized) {
		return nil, false
	}
	verbAt := linkedinScrollVerb.FindStringIndex(normalized)[0]
	beforeVerb := normalized[:verbAt]
	if linkedinNegation.MatchString(beforeVerb) || linkedinQuestion.MatchString(beforeVerb) || linkedinDeferred.MatchString(beforeVerb) {
		return nil, false
	}
	for _, prefix := range []string{
		"should i ", "can i ", "did i ", "i already ", "i just ", "i am ", "i was ", "i will ", "i'll ", "we will ", "we'll ",
	} {
		if strings.HasPrefix(normalized, prefix) {
			return nil, false
		}
	}
	minutes := 5
	if found := linkedinMinutes.FindStringSubmatch(normalized); len(found) == 2 {
		if n, err := strconv.Atoi(found[1]); err == nil && n > 0 {
			minutes = n
		}
	}
	if minutes > 30 {
		minutes = 30
	}
	args, err := json.Marshal(map[string]int{"minutes": minutes})
	return args, err == nil
}
