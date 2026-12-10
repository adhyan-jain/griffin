package domain

import (
	"encoding/json"
	"testing"

	"github.com/google/uuid"
)

func TestSpotifyPlayQuery(t *testing.T) {
	for _, tc := range []struct {
		input, want string
	}{
		{"play Believer on Spotify", "believer"},
		{"please play Believer on Spotify", "believer"},
		{"can you play Believer by Imagine Dragons on Spotify please", "believer by imagine dragons"},
	} {
		got, ok := SpotifyPlayQuery(tc.input)
		if !ok || got != tc.want {
			t.Fatalf("SpotifyPlayQuery(%q) = %q, %v; want %q, true", tc.input, got, ok, tc.want)
		}
	}
	if _, ok := SpotifyPlayQuery("play Spotify"); ok {
		t.Fatal("generic media play must not become a song query")
	}
}

func TestSpotifyPlayVerifiedOutputRequiresReceipt(t *testing.T) {
	id := uuid.New()
	task := &Task{ID: id, ClaimGeneration: 4, InputPayload: json.RawMessage(`{"kind":"phone_control","target_worker":"host:phone","phone_control":{"action":"spotify_play","query":"believer"}}`)}
	intent := SpotifyPlayOf(task)
	if intent == nil {
		t.Fatal("expected Spotify intent")
	}
	good := json.RawMessage(`{"response":"done","receipt":{"intent_id":"` + id.String() + `","claim_generation":4,"query":"believer","state":"play_requested"}}`)
	if got := intent.VerifiedOutput(task, "host:phone", good); got == nil {
		t.Fatal("expected matching receipt to verify")
	}
	bad := json.RawMessage(`{"response":"done","receipt":{"intent_id":"` + id.String() + `","claim_generation":3,"query":"believer","state":"play_requested"}}`)
	if got := intent.VerifiedOutput(task, "host:phone", bad); got != nil {
		t.Fatal("stale receipt must be rejected")
	}
}
