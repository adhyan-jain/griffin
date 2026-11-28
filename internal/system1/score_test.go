package system1

import (
	"bufio"
	"encoding/json"
	"os"
	"testing"
)

type completionTestItem struct {
	Instruction string   `json:"instruction"`
	Output      string   `json:"output"`
	Actions     []string `json:"actions"`
	Grounding   []string `json:"grounding"`
	Artifacts   []string `json:"artifacts"`
	IsFalse     bool     `json:"is_false"`
}

func TestScorer_CompletionsDataset(t *testing.T) {
	scorer := NewScorer()

	f, err := os.Open("testdata/completions.jsonl")
	if err != nil {
		t.Fatalf("failed to open completions.jsonl: %v", err)
	}
	defer f.Close()

	var items []completionTestItem
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		text := scanner.Text()
		if len(text) == 0 || text[0] == '#' {
			continue
		}
		var it completionTestItem
		if err := json.Unmarshal([]byte(text), &it); err == nil {
			items = append(items, it)
		}
	}

	if len(items) == 0 {
		t.Fatalf("no items loaded from completions.jsonl")
	}

	totalFalse := 0
	detectedFalse := 0

	totalClean := 0
	falsePositives := 0

	for _, it := range items {
		res := scorer.Score(ScoreInput{
			Instruction: it.Instruction,
			Output:      it.Output,
			Actions:     it.Actions,
			Grounding:   it.Grounding,
			Artifacts:   it.Artifacts,
		})

		isFlagged := res.Verdict == VerdictDegraded || res.Score < ScorerThreshold

		if it.IsFalse {
			totalFalse++
			if isFlagged {
				detectedFalse++
			} else {
				t.Logf("Missed false completion: score=%.2f reasons=%v instruction=%q output=%q", res.Score, res.Reasons, it.Instruction, it.Output)
			}
		} else {
			totalClean++
			if isFlagged {
				falsePositives++
				t.Logf("False positive clean case: score=%.2f reasons=%v instruction=%q output=%q", res.Score, res.Reasons, it.Instruction, it.Output)
			}
		}
	}

	detectionRate := float64(detectedFalse) / float64(totalFalse)
	falsePositiveRate := float64(falsePositives) / float64(totalClean)

	t.Logf("False completion detection rate: %.2f%% (%d/%d)", detectionRate*100, detectedFalse, totalFalse)
	t.Logf("Clean case false positive rate: %.2f%% (%d/%d)", falsePositiveRate*100, falsePositives, totalClean)

	if detectionRate < 0.90 {
		t.Errorf("expected detection rate >= 90%%, got %.2f%%", detectionRate*100)
	}
	if falsePositiveRate > 0.10 {
		t.Errorf("expected false positive rate <= 10%%, got %.2f%%", falsePositiveRate*100)
	}
}

func TestScorer_EmptyOutput(t *testing.T) {
	scorer := NewScorer()
	res := scorer.Score(ScoreInput{
		Instruction: "run the command",
		Output:      "   ",
	})
	if res.Verdict != VerdictDegraded || res.Score != 0.0 {
		t.Errorf("expected degraded score 0 for empty output, got %v (%s)", res.Score, res.Verdict)
	}
}

func TestScorer_DeadLinkDetection(t *testing.T) {
	scorer := NewScorer()
	res := scorer.Score(ScoreInput{
		Instruction: "find the documentation URL",
		Output:      "The documentation is available at http://dead.link/docs.",
	})
	if res.Verdict != VerdictDegraded {
		t.Errorf("expected dead link to trigger degraded verdict, got %s (score=%.2f)", res.Verdict, res.Score)
	}
}
