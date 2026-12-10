package domain

import "time"

// MorningSnapshot is the shadow brief recorded for one owner-local day.
type MorningSnapshot struct {
	AsOf     time.Time        `json:"as_of"`
	Outcome  string           `json:"outcome"`
	Sections []MorningSection `json:"sections"`
}

type MorningSection struct {
	Name              string     `json:"name"`
	State             string     `json:"state"`
	Coverage          string     `json:"coverage"`
	UnavailableReason string     `json:"unavailable_reason,omitempty"`
	ObservedAt        *time.Time `json:"observed_at,omitempty"`
	// LastVerifiedAt tracks source coverage. Individual records retain their own timestamps.
	LastVerifiedAt *time.Time    `json:"last_verified_at"`
	Items          []MorningItem `json:"items"`
}

type MorningItem struct {
	ID         string     `json:"id"`
	Text       string     `json:"text"`
	RecordedAt *time.Time `json:"recorded_at,omitempty"`
	DueAt      *time.Time `json:"due_at,omitempty"`
}
