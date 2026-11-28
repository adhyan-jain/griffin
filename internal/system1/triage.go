package system1

import (
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// TriageResult contains the classification label, probability, deadline, and assessment links.
type TriageResult struct {
	Class    string     `json:"class"`
	P        float64    `json:"p"`
	Deadline *time.Time `json:"deadline,omitempty"`
	Links    []string   `json:"links,omitempty"`
}

// Triage classifies inbound emails/messages into 5 actionable classes.
type Triage struct {
	model *Model
}

// NewTriage loads the embedded triage model.
func NewTriage() (*Triage, error) {
	m, err := Load("triage")
	if err != nil {
		return nil, fmt.Errorf("failed to load triage model: %w", err)
	}
	return &Triage{model: m}, nil
}

// NewTriageWithModel creates a Triage classifier with a specific model.
func NewTriageWithModel(m *Model) *Triage {
	return &Triage{model: m}
}

var (
	// urlRegex finds web URLs
	urlRegex = regexp.MustCompile(`https?://[^\s<>"]+`)

	// assessmentDomains covers prominent coding assessment platforms
	assessmentPlatformKeywords = []string{
		"hackerrank.com", "codility.com", "mettl.com", "testgorilla.com",
		"codesignal.com", "leetcode.com", "hirevue.com", "hackerearth.com",
		"assessment.", "test-window", "/challenge/", "/assessment/", "/eval/",
	}

	// relativeHoursRegex matches "within 48 hours", "in 72 hours", "expires in 48 hours", "valid for 72 hours"
	relativeHoursRegex = regexp.MustCompile(`(?i)(?:within|in|valid for|expires in)\s+(\d+)\s+hours?`)
	// relativeDaysRegex matches "within 5 days", "in 3 days"
	relativeDaysRegex = regexp.MustCompile(`(?i)(?:within|in|valid for|expires in)\s+(\d+)\s+days?`)

	// absoluteDateISTRegex matches e.g. "November 30, 2026 at 23:59 IST", "Dec 4, 2026 18:00 IST", "Nov 29, 2026 21:00 IST"
	absoluteDateISTRegex = regexp.MustCompile(`(?i)(?:before|by|deadline:?|until)?\s*([A-Za-z]+)\s+(\d{1,2}),?\s+(\d{4})(?:\s+at)?\s+(\d{1,2}):(\d{2})\s*(?:IST)?`)
)

func istLocation() *time.Location {
	loc, err := time.LoadLocation("Asia/Kolkata")
	if err != nil {
		loc = time.FixedZone("IST", 5*3600+30*60)
	}
	return loc
}

// Classify classifies subject and body into one of 5 classes, extracting links and deadlines.
func (t *Triage) Classify(subject, body string, now time.Time) TriageResult {
	combined := fmt.Sprintf("Subject: %s\n\n%s", subject, body)

	var class string
	var p float64
	if t != nil && t.model != nil {
		pred := t.model.Predict(combined)
		class = pred.Label
		p = pred.P
	}

	links := extractAssessmentLinks(combined)
	deadline := extractDeadline(combined, now)

	// If assessment links were detected and class was unconfident or predicted something else,
	// high-precision assessment link presence strongly hints ASSESSMENT_LINK.
	if len(links) > 0 && class != "ASSESSMENT_LINK" && (p < 0.6 || class == "POSITIVE_INTEREST") {
		// When test platforms are explicitly linked with instructions, it's an assessment link
		class = "ASSESSMENT_LINK"
	}

	return TriageResult{
		Class:    class,
		P:        p,
		Deadline: deadline,
		Links:    links,
	}
}

func extractAssessmentLinks(text string) []string {
	matches := urlRegex.FindAllString(text, -1)
	var links []string
	seen := make(map[string]bool)

	for _, raw := range matches {
		cleaned := strings.TrimRight(raw, ".,;:!?)'\"")
		parsed, err := url.Parse(cleaned)
		if err != nil || parsed.Host == "" {
			continue
		}
		hostAndPath := strings.ToLower(parsed.Host + parsed.Path)
		isPlatform := false
		for _, kw := range assessmentPlatformKeywords {
			if strings.Contains(hostAndPath, kw) {
				isPlatform = true
				break
			}
		}
		if isPlatform && !seen[cleaned] {
			seen[cleaned] = true
			links = append(links, cleaned)
		}
	}
	return links
}

var monthNames = map[string]time.Month{
	"jan": time.January, "january": time.January,
	"feb": time.February, "february": time.February,
	"mar": time.March, "march": time.March,
	"apr": time.April, "april": time.April,
	"may": time.May,
	"jun": time.June, "june": time.June,
	"jul": time.July, "july": time.July,
	"aug": time.August, "august": time.August,
	"sep": time.September, "september": time.September,
	"oct": time.October, "october": time.October,
	"nov": time.November, "november": time.November,
	"dec": time.December, "december": time.December,
}

func extractDeadline(text string, now time.Time) *time.Time {
	loc := istLocation()

	// 1. Check absolute IST date/time format
	if m := absoluteDateISTRegex.FindStringSubmatch(text); len(m) == 6 {
		monthStr := strings.ToLower(m[1])
		month, ok := monthNames[monthStr]
		if ok {
			day, _ := strconv.Atoi(m[2])
			year, _ := strconv.Atoi(m[3])
			hour, _ := strconv.Atoi(m[4])
			min, _ := strconv.Atoi(m[5])
			if year > 2000 && day >= 1 && day <= 31 && hour >= 0 && hour <= 23 && min >= 0 && min <= 59 {
				dt := time.Date(year, month, day, hour, min, 0, 0, loc)
				return &dt
			}
		}
	}

	// 2. Check relative hours
	if m := relativeHoursRegex.FindStringSubmatch(text); len(m) == 2 {
		hrs, _ := strconv.Atoi(m[1])
		if hrs > 0 {
			dt := now.Add(time.Duration(hrs) * time.Hour).In(loc)
			return &dt
		}
	}

	// 3. Check relative days
	if m := relativeDaysRegex.FindStringSubmatch(text); len(m) == 2 {
		days, _ := strconv.Atoi(m[1])
		if days > 0 {
			dt := now.Add(time.Duration(days) * 24 * time.Hour).In(loc)
			return &dt
		}
	}

	return nil
}
