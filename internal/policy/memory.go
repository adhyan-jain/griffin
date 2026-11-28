package policy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/griffin/core/internal/domain"
)

var (
	companySlugRe = regexp.MustCompile(`^[a-z0-9-]+$`)
)

// PermissionKey canonicalises an action into the key permission memory counts under:
// class|device|capability|app|scope, lowercased. scope is "domain:<email domain>", "company:<slug>",
// "contact:<name>" or "" — never a full address, so one rule covers one kind of recipient.
func PermissionKey(a Action, scope string) string {
	return strings.ToLower(fmt.Sprintf("%s|%s|%s|%s|%s",
		a.Class,
		a.Device,
		a.Capability,
		a.App,
		scope,
	))
}

// ScopeOf derives the scope from an outward payload: the email domain of a recipient address, the company slug
// of a LinkedIn target, the contact name for calls, the bash command prefix (first 2 tokens), or the file path root (exact dir).
// ok is false when nothing safe can be derived (then no memory is kept and no rule can ever be suggested).
func ScopeOf(class Class, recipient string) (scope string, ok bool) {
	recipient = strings.TrimSpace(recipient)
	if recipient == "" {
		return "", false
	}

	// 1. File path root: starts with "/" or "dir:" or "folder:"
	if strings.HasPrefix(recipient, "/") || strings.HasPrefix(recipient, "dir:") || strings.HasPrefix(recipient, "folder:") {
		rawPath := strings.TrimPrefix(strings.TrimPrefix(recipient, "dir:"), "folder:")
		cleaned := path.Clean(rawPath)
		if path.IsAbs(cleaned) && cleaned != "/" && !containsDotDot(cleaned) {
			dir := cleaned
			if !strings.HasSuffix(rawPath, "/") && path.Ext(cleaned) != "" {
				dir = path.Dir(cleaned)
			}
			if dir != "/" && dir != "." {
				return "dir:" + dir, true
			}
		}
		return "", false
	}

	// 2. Bash command prefix (first 2 tokens)
	if strings.HasPrefix(recipient, "cmd:") {
		cmdStr := strings.TrimSpace(strings.TrimPrefix(recipient, "cmd:"))
		tokens := strings.Fields(cmdStr)
		if len(tokens) >= 2 {
			return "cmd:" + tokens[0] + " " + tokens[1], true
		} else if len(tokens) == 1 {
			return "cmd:" + tokens[0], true
		}
		return "", false
	}

	switch class {
	case Send, Draft:
		// Email recipient: extract domain
		addr := recipient
		if strings.Contains(addr, "<") && strings.Contains(addr, ">") {
			start := strings.Index(addr, "<")
			end := strings.Index(addr, ">")
			if start < end {
				addr = addr[start+1 : end]
			}
		}
		addr = strings.TrimSpace(addr)
		if strings.Contains(addr, "@") {
			parts := strings.Split(addr, "@")
			if len(parts) == 2 {
				user := strings.TrimSpace(parts[0])
				dom := strings.ToLower(strings.TrimSpace(parts[1]))
				// Validate email: user and domain must be non-empty and well-formed
				if len(user) > 0 && !strings.ContainsAny(user, " \t\r\n<>\"'\\;,:/") &&
					len(dom) >= 3 && strings.Contains(dom, ".") && !strings.HasPrefix(dom, ".") && !strings.HasSuffix(dom, ".") && !strings.ContainsAny(dom, " \t\r\n<>\"'\\;,:/") {
					return "domain:" + dom, true
				}
			}
		}
		// LinkedIn company target
		if strings.HasPrefix(recipient, "company:") {
			slug := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(recipient, "company:")))
			if len(slug) >= 2 && companySlugRe.MatchString(slug) {
				return "company:" + slug, true
			}
		}
		return "", false

	case Call:
		name := strings.ToLower(strings.TrimSpace(recipient))
		if len(name) >= 1 && len(name) <= 50 && !strings.ContainsAny(name, "@<>\n\r\t\"'\\;,:") {
			return "contact:" + name, true
		}
		return "", false

	case Submit:
		if strings.HasPrefix(recipient, "company:") {
			slug := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(recipient, "company:")))
			if len(slug) >= 2 && companySlugRe.MatchString(slug) {
				return "company:" + slug, true
			}
		}
		return "", false

	default:
		return "", false
	}
}

type DecisionType string

const (
	DecisionApproved       DecisionType = "approved"
	DecisionApprovedEdited DecisionType = "approved_edited"
	DecisionDenied         DecisionType = "denied"
)

type MemoryRow struct {
	UserID                     uuid.UUID
	Key                        string
	Class                      Class
	TimesApproved, TimesDenied int
	TimesEdited                int
	ConsecutiveUnedited        int
	LastDeniedAt, SuggestedAt  *time.Time
	DismissedUntil             *time.Time
	LastDecisionAt             time.Time
	SuggestionState            string // none|suggested|accepted|dismissed
	AcceptedRule               *Rule
	Notes                      string
}

type MemoryStore interface {
	// Record applies one decision atomically (INSERT … ON CONFLICT DO UPDATE) and returns the updated row.
	Record(ctx context.Context, userID uuid.UUID, key string, class Class, d DecisionType, at time.Time) (MemoryRow, error)
	ListSuggested(ctx context.Context, userID uuid.UUID) ([]MemoryRow, error)
	Get(ctx context.Context, userID uuid.UUID, key string) (MemoryRow, error) // domain.ErrNotFound when absent
	SetState(ctx context.Context, userID uuid.UUID, key, state string, rule *Rule, until *time.Time) error
}

// SuggestAfter is how many consecutive unedited approvals make a suggestion (env PERMISSION_SUGGEST_AFTER).
const SuggestAfter = 5

func getSuggestAfter() int {
	if val := os.Getenv("PERMISSION_SUGGEST_AFTER"); val != "" {
		if n, err := strconv.Atoi(val); err == nil && n > 0 {
			return n
		}
	}
	return SuggestAfter
}

// ShouldSuggest reports whether row now warrants an auto-approve suggestion: enough unedited approvals in a row,
// no denial in the last 30 days, not dismissed, and no existing rule in p already matching.
func ShouldSuggest(row MemoryRow, p Policy, now time.Time) bool {
	if row.ConsecutiveUnedited < getSuggestAfter() {
		return false
	}
	if row.LastDeniedAt != nil && now.Sub(*row.LastDeniedAt) <= 30*24*time.Hour {
		return false
	}
	if row.SuggestionState == "accepted" {
		return false
	}
	if row.SuggestionState == "dismissed" && row.DismissedUntil == nil {
		return false // permanently dismissed
	}
	if row.DismissedUntil != nil && now.Before(*row.DismissedUntil) {
		return false // snoozed
	}

	parts := strings.Split(row.Key, "|")
	if len(parts) == 5 {
		act := Action{
			Class:      Class(parts[0]),
			Device:     parts[1],
			Capability: parts[2],
			App:        parts[3],
		}
		scope := parts[4]
		if strings.HasPrefix(scope, "dir:") {
			act.Path = strings.TrimPrefix(scope, "dir:")
		} else {
			act.Contact = scope
		}
		for _, r := range p.Rules {
			if r.Mode == Auto && r.matches(act) {
				return false
			}
		}
	}
	return true
}

// SuggestedRule builds the Auto rule an accepted suggestion adds; it is validated with Policy.Validate before saving.
func SuggestedRule(row MemoryRow) (Rule, error) {
	parts := strings.Split(row.Key, "|")
	if len(parts) != 5 {
		return Rule{}, fmt.Errorf("invalid permission key: %s", row.Key)
	}
	rule := Rule{
		Class:      Class(parts[0]),
		Device:     parts[1],
		Capability: parts[2],
		App:        parts[3],
		Mode:       Auto,
	}
	scope := parts[4]
	if strings.HasPrefix(scope, "dir:") {
		rule.Folder = strings.TrimPrefix(scope, "dir:")
	} else if scope != "" {
		rule.Contact = scope
	}
	if err := rule.validate(); err != nil {
		return Rule{}, err
	}
	return rule, nil
}

type PolicyStore interface {
	Get(ctx context.Context, userID uuid.UUID) (Policy, error)
	Put(ctx context.Context, userID uuid.UUID, p Policy) error
}

type Memory struct {
	Store  MemoryStore
	Policy PolicyStore
	Notify func(ctx context.Context, userID uuid.UUID, row MemoryRow) // posts the JJ message + outbox row
	Now    func() time.Time
}

func (m *Memory) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return time.Now().UTC()
}

// OnDecided is wired into TaskEngine.OnActionDecided / OnOutreachDecided / OnPackageDecided. It never fails the
// decision: errors are logged and the decision stands.
func (m *Memory) OnDecided(ctx context.Context, a *domain.Approval, approved, edited bool) {
	if m.Store == nil || a == nil {
		return
	}

	class, act, recipient, ok := parseApprovalTarget(a)
	if !ok {
		return
	}

	scope, ok := ScopeOf(class, recipient)
	if !ok {
		return
	}
	act.Contact = scope
	key := PermissionKey(act, scope)

	dec := DecisionApproved
	if !approved {
		dec = DecisionDenied
	} else if edited {
		dec = DecisionApprovedEdited
	}

	now := m.now()
	row, err := m.Store.Record(ctx, a.UserID, key, class, dec, now)
	if err != nil {
		slog.Warn("permission memory record failed", "key", key, "err", err)
		return
	}

	var p Policy
	if m.Policy != nil {
		if loaded, err := m.Policy.Get(ctx, a.UserID); err == nil {
			p = loaded
		} else {
			p = DefaultPolicy()
		}
	} else {
		p = DefaultPolicy()
	}

	if ShouldSuggest(row, p, now) {
		if err := m.Store.SetState(ctx, a.UserID, key, "suggested", nil, nil); err != nil {
			slog.Warn("permission memory set state failed", "key", key, "err", err)
			return
		}
		row.SuggestionState = "suggested"
		t := now
		row.SuggestedAt = &t
		if m.Notify != nil {
			m.Notify(ctx, a.UserID, row)
		}
	}
}

// Accept adds the suggested rule (owner-only: callers pass the Origin and Accept refuses Scheduled).
func (m *Memory) Accept(ctx context.Context, userID uuid.UUID, key string, origin string) (Rule, error) {
	if strings.ToLower(origin) == "scheduled" {
		return Rule{}, errors.New("accept from scheduled is refused")
	}

	row, err := m.Store.Get(ctx, userID, key)
	if err != nil {
		return Rule{}, err
	}

	rule, err := SuggestedRule(row)
	if err != nil {
		return Rule{}, err
	}

	now := m.now()
	var p Policy
	if m.Policy != nil {
		p, err = m.Policy.Get(ctx, userID)
		if err != nil {
			return Rule{}, err
		}
	} else {
		p = DefaultPolicy()
	}

	p.Rules = append(p.Rules, rule)
	if err := p.Validate(now); err != nil {
		return Rule{}, fmt.Errorf("validating policy with accepted rule: %w", err)
	}

	if m.Policy != nil {
		if err := m.Policy.Put(ctx, userID, p); err != nil {
			return Rule{}, fmt.Errorf("saving policy with accepted rule: %w", err)
		}
	}

	if err := m.Store.SetState(ctx, userID, key, "accepted", &rule, nil); err != nil {
		return Rule{}, err
	}

	return rule, nil
}

// Dismiss snoozes the suggestion for 14 days or permanently ignores it.
func (m *Memory) Dismiss(ctx context.Context, userID uuid.UUID, key string, permanent bool) error {
	var until *time.Time
	if !permanent {
		t := m.now().Add(14 * 24 * time.Hour)
		until = &t
	}
	return m.Store.SetState(ctx, userID, key, "dismissed", nil, until)
}

// AutoApproves reports whether an accepted Auto rule covers this outward action; the agent gate uses it to skip
// creating an Approval for a Scheduled action (an APPROVED audit row is still written with the digest).
func (m *Memory) AutoApproves(ctx context.Context, userID uuid.UUID, a Action, scope string) (ruleID string, ok bool, err error) {
	matchAct := a
	if matchAct.Contact == "" && scope != "" {
		matchAct.Contact = scope
	}
	if matchAct.Path == "" && strings.HasPrefix(scope, "dir:") {
		matchAct.Path = strings.TrimPrefix(scope, "dir:")
	}

	key := PermissionKey(matchAct, scope)
	// Invariant: auto-approval rules NEVER auto-approve tasks where the original action pattern had an edit within the last 5 approvals.
	if m.Store != nil {
		if row, err := m.Store.Get(ctx, userID, key); err == nil {
			if row.ConsecutiveUnedited < 5 {
				return "", false, nil
			}
		}
	}

	if m.Policy == nil {
		return "", false, nil
	}

	p, err := m.Policy.Get(ctx, userID)
	if err != nil {
		return "", false, err
	}

	for _, r := range p.Rules {
		if r.Mode == Auto && r.matches(matchAct) {
			return describe(r), true, nil
		}
	}

	return "", false, nil
}

func parseApprovalTarget(a *domain.Approval) (Class, Action, string, bool) {
	var payload map[string]any
	if err := json.Unmarshal(a.ActionPayload, &payload); err != nil || payload == nil {
		return "", Action{}, "", false
	}

	class := Send
	if a.ActionType == domain.PackageApprovalAction {
		class = Submit
	}

	var (
		app, channel, device, capability, recipient string
	)
	for k, v := range payload {
		val, _ := v.(string)
		if val == "" {
			continue
		}
		switch strings.ToLower(k) {
		case "contact", "recipient", "to", "target":
			if recipient == "" {
				recipient = val
			}
		case "app":
			if app == "" {
				app = val
			}
		case "channel":
			if channel == "" {
				channel = val
			}
		case "device":
			if device == "" {
				device = val
			}
		case "capability":
			if capability == "" {
				capability = val
			}
		case "command":
			if recipient == "" {
				recipient = "cmd:" + val
			}
		case "path":
			if recipient == "" {
				recipient = "dir:" + val
			}
		}
	}
	if channel != "" {
		app = channel
	}

	if capability != "" && !domain.AllHostCapabilities[capability] {
		capability = ""
	}
	if capability == "" {
		if strings.EqualFold(app, "whatsapp") {
			capability = domain.HostCapMessaging
		}
	}

	if recipient == "" {
		return "", Action{}, "", false
	}

	act := Action{
		Class:      class,
		Device:     device,
		Capability: capability,
		App:        app,
	}

	return class, act, recipient, true
}
