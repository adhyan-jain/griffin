package system1

import (
	"bufio"
	"encoding/json"
	"os"
	"testing"
)

func TestRouter_AccuracyOnSyntheticDataset(t *testing.T) {
	router, err := NewRouter()
	if err != nil {
		t.Fatalf("failed to initialize router: %v", err)
	}

	f, err := os.Open("data/router_synthetic.jsonl")
	if err != nil {
		t.Fatalf("failed to open router_synthetic.jsonl: %v", err)
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	var items []TrainItem
	for scanner.Scan() {
		text := scanner.Text()
		if len(text) == 0 || text[0] == '#' {
			continue
		}
		var it TrainItem
		if err := json.Unmarshal([]byte(text), &it); err == nil && it.Text != "" {
			items = append(items, it)
		}
	}

	if len(items) == 0 {
		t.Fatalf("no items loaded from router_synthetic.jsonl")
	}

	correct := 0
	for _, it := range items {
		res := router.Route(it.Text)
		if res.Domain == it.Label {
			correct++
		}
	}

	acc := float64(correct) / float64(len(items))
	t.Logf("Router top-1 accuracy on synthetic dataset: %.2f%% (%d/%d)", acc*100, correct, len(items))

	if acc < 0.90 {
		t.Errorf("expected router accuracy >= 90%%, got %.2f%%", acc*100)
	}
}

func TestRouter_ThresholdingAndDomains(t *testing.T) {
	router, err := NewRouter()
	if err != nil {
		t.Fatalf("failed to initialize router: %v", err)
	}

	tests := []struct {
		input          string
		expectedDomain string
		mustBeConf     bool
	}{
		{
			input:          "fix race condition in concurrent map access in worker pool",
			expectedDomain: "engineering",
			mustBeConf:     true,
		},
		{
			input:          "calculate my total monthly expenses and categorize spending",
			expectedDomain: "finance",
			mustBeConf:     true,
		},
		{
			input:          "find software engineering internships for summer 2027",
			expectedDomain: "career",
			mustBeConf:     true,
		},
		{
			input:          "hello there good morning how are you doing today",
			expectedDomain: "smalltalk",
			mustBeConf:     true,
		},
		{
			input:          "restart the griffin server daemon service",
			expectedDomain: "command",
			mustBeConf:     true,
		},
		{
			input:          "explain how the Raft consensus algorithm guarantees leader election and safety",
			expectedDomain: "learning",
			mustBeConf:     true,
		},
	}

	for _, tc := range tests {
		res := router.Route(tc.input)
		if res.Domain != tc.expectedDomain {
			t.Errorf("input %q: expected domain %q, got %q (p=%.2f)", tc.input, tc.expectedDomain, res.Domain, res.P)
		}
		if tc.mustBeConf && !res.Confident {
			t.Errorf("input %q: expected confident route (p >= %.2f), got p=%.2f", tc.input, RouterThreshold, res.P)
		}
	}
}
