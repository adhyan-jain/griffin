package domain

import (
	"encoding/json"
	"regexp"
	"strings"

	"github.com/google/uuid"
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

type SpotifyPlayIntent struct {
	Kind         string `json:"kind"`
	TargetWorker string `json:"target_worker"`
	Query        string `json:"query"`
}

func SpotifyPlayOf(task *Task) *SpotifyPlayIntent {
	var p struct {
		Kind         string                         `json:"kind"`
		TargetWorker string                         `json:"target_worker"`
		PhoneControl struct{ Action, Query string } `json:"phone_control"`
	}
	if task == nil || json.Unmarshal(task.InputPayload, &p) != nil || p.Kind != "phone_control" || p.PhoneControl.Action != "spotify_play" || strings.TrimSpace(p.PhoneControl.Query) == "" {
		return nil
	}
	return &SpotifyPlayIntent{Kind: p.Kind, TargetWorker: p.TargetWorker, Query: p.PhoneControl.Query}
}

func (p *SpotifyPlayIntent) VerifiedOutput(task *Task, worker string, output json.RawMessage) json.RawMessage {
	var out struct {
		Receipt struct {
			IntentID   uuid.UUID `json:"intent_id"`
			Generation int64     `json:"claim_generation"`
			Query      string    `json:"query"`
			State      string    `json:"state"`
		} `json:"receipt"`
		Response string `json:"response"`
	}
	if json.Unmarshal(output, &out) != nil || p.TargetWorker != worker || out.Receipt.IntentID != task.ID || out.Receipt.Generation != task.ClaimGeneration || task.ClaimGeneration <= 0 || out.Receipt.Query != p.Query || out.Receipt.State != "play_requested" {
		return nil
	}
	out.Response = "Android accepted the Spotify playback request."
	canonical, _ := json.Marshal(out)
	return canonical
}
