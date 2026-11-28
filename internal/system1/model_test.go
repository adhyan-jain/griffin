package system1

import (
	"strings"
	"testing"
	"time"
)

func TestModelLoad(t *testing.T) {
	router, err := Load("router")
	if err != nil {
		t.Fatalf("failed to load router model: %v", err)
	}
	if len(router.Labels) != 13 {
		t.Errorf("expected 13 labels in router, got %d", len(router.Labels))
	}
	if len(router.Vocab) == 0 {
		t.Errorf("expected non-empty vocabulary in router")
	}

	triage, err := Load("triage")
	if err != nil {
		t.Fatalf("failed to load triage model: %v", err)
	}
	if len(triage.Labels) != 5 {
		t.Errorf("expected 5 labels in triage, got %d", len(triage.Labels))
	}
	if len(triage.Vocab) == 0 {
		t.Errorf("expected non-empty vocabulary in triage")
	}
}

func TestModelPredictLatency(t *testing.T) {
	router, err := Load("router")
	if err != nil {
		t.Fatalf("failed to load router model: %v", err)
	}

	// 2,000 characters sample text
	sample := strings.Repeat("Please analyze the backend architecture of this distributed system and refactor the code. ", 25)
	if len(sample) < 2000 {
		sample += strings.Repeat("x", 2000-len(sample))
	}

	start := time.Now()
	pred := router.Predict(sample)
	elapsed := time.Since(start)

	if elapsed > 5*time.Millisecond {
		t.Errorf("prediction took %v; expected < 5ms", elapsed)
	}
	if pred.Label == "" || pred.P <= 0 {
		t.Errorf("expected valid prediction, got label=%q p=%v", pred.Label, pred.P)
	}
}

func BenchmarkModelPredict(b *testing.B) {
	router, err := Load("router")
	if err != nil {
		b.Fatalf("failed to load router: %v", err)
	}

	text := strings.Repeat("Please investigate the memory leak in the concurrent cache worker pool. ", 30)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = router.Predict(text)
	}
}
