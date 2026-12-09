package domain

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/google/uuid"
)

// The pilot has one package with an unambiguous identity on Android.
const SpotifyPackage = "com.spotify.music"
const PhoneLaunchWindow = 2 * time.Minute

func IsSpotifyLaunch(message string) bool {
	switch strings.TrimSuffix(strings.ToLower(strings.Join(strings.Fields(message), " ")), ".") {
	case "open spotify", "launch spotify", "open spotify on my phone", "launch spotify on my phone":
		return true
	}
	return false
}

type PhoneLaunchIntent struct {
	Kind           string    `json:"kind"`
	Package        string    `json:"package"`
	WorkerID       string    `json:"target_worker"`
	ConversationID uuid.UUID `json:"conversation_id"`
	Requires       []string  `json:"requires"`
}

func PhoneLaunchOf(task *Task) *PhoneLaunchIntent {
	var p PhoneLaunchIntent
	if task == nil || json.Unmarshal(task.InputPayload, &p) != nil || p.Kind != "phone_app_launch" {
		return nil
	}
	return &p
}

type launchReceipt struct {
	IntentID   uuid.UUID `json:"intent_id"`
	Generation int64     `json:"claim_generation"`
	Package    string    `json:"package"`
	State      string    `json:"state"`
}

// VerifiedOutput stores only the observed device event. Free-form device output
// cannot introduce follow-up actions or trigger a model-generated summary.
func (p *PhoneLaunchIntent) VerifiedOutput(task *Task, worker string, output json.RawMessage) json.RawMessage {
	var out struct {
		Receipt  launchReceipt `json:"receipt"`
		Response string        `json:"response"`
	}
	if json.Unmarshal(output, &out) != nil || worker != p.WorkerID || p.Package != SpotifyPackage ||
		out.Receipt.IntentID != task.ID || out.Receipt.Generation != task.ClaimGeneration || task.ClaimGeneration <= 0 ||
		out.Receipt.Package != p.Package || out.Receipt.State != "intent_accepted" {
		return nil
	}
	out.Response = "Android accepted the Spotify launch."
	canonical, _ := json.Marshal(out)
	return canonical
}
