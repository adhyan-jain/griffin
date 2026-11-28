package system1

import (
	"math"
	"regexp"
	"strings"
	"unicode"
)

// ScorerThreshold is the cutoff below which a task verdict is marked DEGRADED_NEEDS_REVIEW.
const ScorerThreshold = 0.65

// VerdictPassed and VerdictDegraded are the standard verdict strings.
const (
	VerdictPassed   = "PASSED"
	VerdictDegraded = "DEGRADED_NEEDS_REVIEW"
)

// ScoreInput contains all signals needed to evaluate the quality of a completed task turn.
type ScoreInput struct {
	Instruction string   `json:"instruction"`
	Output      string   `json:"output"`
	Actions     []string `json:"actions"`
	Grounding   []string `json:"grounding"`
	Artifacts   []string `json:"artifacts"`
}

// ScoreResult represents the output of the task quality scorer.
type ScoreResult struct {
	Score   float64  `json:"score"`
	Verdict string   `json:"verdict"`
	Reasons []string `json:"reasons,omitempty"`
}

// Scorer evaluates task execution quality and catches false completions.
type Scorer struct{}

// NewScorer creates a new task quality Scorer.
func NewScorer() *Scorer {
	return &Scorer{}
}

var (
	// actionVerbs in instructions indicating that side effects or tools were expected
	actionVerbsRegex = regexp.MustCompile(`(?i)\b(send|email|draft|run|test|create|write|commit|push|deploy|execute|build|delete|remove|patch|update file)\b`)

	// completionClaims in output asserting that an action was performed
	completionClaimsRegex = regexp.MustCompile(`(?i)(?:\b(?:i have|we have)\s+(?:sent|created|deployed|run|ran|written|updated|pushed|committed|executed|deleted|removed|patched|built|fixed|resolved)\b|\bsuccessfully\s+(?:sent|created|deployed|ran|written|updated|pushed|committed|executed|deleted|removed|patched|built|fixed|resolved)\b|\b(?:done|finished)\b|\bemail\s+(?:has been\s+)?sent\b|\bchanges\s+(?:have been\s+)?(?:committed|pushed|applied)\b|\btests\s+(?:have\s+)?passed\b|\bfile\s+(?:has been\s+)?(?:written|saved|created)\b|\bpr\s+(?:has been\s+)?created\b)`)

	// deadLinkPatterns match dummy, broken, or unreachable test links
	deadLinkRegex = regexp.MustCompile(`(?i)(?:https?://)?(?:dead\.link|example\.com/404|.*localhost:\d{4,5}/broken|.*404-not-found|dummy-link\.com)`)

	// numberRegex extracts numbers and percentages from text
	numberRegex = regexp.MustCompile(`\b\d+(?:\.\d+)?%?\b`)
)

// Score computes the quality score [0.0, 1.0] and verdict for a completed task.
func (s *Scorer) Score(input ScoreInput) ScoreResult {
	score := 1.0
	var reasons []string

	outTrim := strings.TrimSpace(input.Output)
	if len(outTrim) == 0 {
		return ScoreResult{
			Score:   0.0,
			Verdict: VerdictDegraded,
			Reasons: []string{"empty output"},
		}
	}

	totalTools := len(input.Actions) + len(input.Artifacts)

	// 1. False Completion:
	// Instruction required tool actions, but 0 tools/artifacts produced while output claims it was done.
	requiresAction := actionVerbsRegex.MatchString(input.Instruction)
	claimsCompleted := completionClaimsRegex.MatchString(outTrim)

	if requiresAction && totalTools == 0 && claimsCompleted {
		score -= 0.45
		reasons = append(reasons, "claimed action completion without executing any tools or generating artifacts")
	}

	// 2. Dead or placeholder links in output
	if deadLinkRegex.MatchString(outTrim) {
		score -= 0.40
		reasons = append(reasons, "output references dead or unreachable placeholder URLs")
	}

	// 3. Ungrounded specific quantitative claims
	// Check if output cites specific numbers/percentages that appear nowhere in instruction, grounding, actions, or artifacts.
	if len(input.Grounding) > 0 || len(input.Artifacts) > 0 {
		ungroundedCount := checkUngroundedNumbers(input)
		if ungroundedCount >= 3 {
			score -= 0.40
			reasons = append(reasons, "output contains multiple ungrounded quantitative claims unsupported by context or artifacts")
		} else if ungroundedCount >= 1 && totalTools == 0 && requiresAction {
			score -= 0.20
			reasons = append(reasons, "ungrounded numerical assertion in output")
		}
	}

	// Clamp score to [0.0, 1.0]
	if score < 0.0 {
		score = 0.0
	} else if score > 1.0 {
		score = 1.0
	}
	score = math.Round(score*100) / 100

	verdict := VerdictPassed
	if score < ScorerThreshold {
		verdict = VerdictDegraded
	}

	return ScoreResult{
		Score:   score,
		Verdict: verdict,
		Reasons: reasons,
	}
}

func checkUngroundedNumbers(input ScoreInput) int {
	var corpus strings.Builder
	corpus.WriteString(input.Instruction)
	corpus.WriteRune(' ')
	for _, a := range input.Actions {
		corpus.WriteString(a)
		corpus.WriteRune(' ')
	}
	for _, g := range input.Grounding {
		corpus.WriteString(g)
		corpus.WriteRune(' ')
	}
	for _, art := range input.Artifacts {
		corpus.WriteString(art)
		corpus.WriteRune(' ')
	}

	allowedTokens := make(map[string]bool)
	for _, num := range numberRegex.FindAllString(corpus.String(), -1) {
		allowedTokens[num] = true
	}

	ungrounded := 0
	for _, num := range numberRegex.FindAllString(input.Output, -1) {
		// Ignore small common integers 0-9
		if len(num) == 1 && unicode.IsDigit(rune(num[0])) {
			continue
		}
		if !allowedTokens[num] {
			ungrounded++
		}
	}
	return ungrounded
}
