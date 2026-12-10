package domain

import "testing"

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
