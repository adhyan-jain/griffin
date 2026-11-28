package policy

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/griffin/core/internal/domain"
)

type fakeMemoryStore struct {
	rows map[string]MemoryRow
}

func newFakeMemoryStore() *fakeMemoryStore {
	return &fakeMemoryStore{rows: make(map[string]MemoryRow)}
}

func (s *fakeMemoryStore) Record(_ context.Context, userID uuid.UUID, key string, class Class, d DecisionType, at time.Time) (MemoryRow, error) {
	k := userID.String() + ":" + key
	row, exists := s.rows[k]
	if !exists {
		row = MemoryRow{
			UserID:          userID,
			Key:             key,
			Class:           class,
			SuggestionState: "none",
			LastDecisionAt:  at,
		}
	}
	switch d {
	case DecisionApproved:
		row.TimesApproved++
		row.ConsecutiveUnedited++
	case DecisionApprovedEdited:
		row.TimesApproved++
		row.TimesEdited++
		row.ConsecutiveUnedited = 0
	case DecisionDenied:
		row.TimesDenied++
		row.ConsecutiveUnedited = 0
		t := at
		row.LastDeniedAt = &t
	}
	row.LastDecisionAt = at
	s.rows[k] = row
	return row, nil
}

func (s *fakeMemoryStore) ListSuggested(_ context.Context, userID uuid.UUID) ([]MemoryRow, error) {
	var result []MemoryRow
	for _, row := range s.rows {
		if row.UserID == userID && row.SuggestionState == "suggested" {
			result = append(result, row)
		}
	}
	return result, nil
}

func (s *fakeMemoryStore) Get(_ context.Context, userID uuid.UUID, key string) (MemoryRow, error) {
	k := userID.String() + ":" + key
	row, exists := s.rows[k]
	if !exists {
		return MemoryRow{}, domain.ErrNotFound
	}
	return row, nil
}

func (s *fakeMemoryStore) SetState(_ context.Context, userID uuid.UUID, key, state string, rule *Rule, until *time.Time) error {
	k := userID.String() + ":" + key
	row, exists := s.rows[k]
	if !exists {
		return domain.ErrNotFound
	}
	row.SuggestionState = state
	row.AcceptedRule = rule
	row.DismissedUntil = until
	if state == "suggested" && row.SuggestedAt == nil {
		t := time.Now().UTC()
		row.SuggestedAt = &t
	}
	s.rows[k] = row
	return nil
}

type fakePolicyStore struct {
	policies map[uuid.UUID]Policy
}

func newFakePolicyStore() *fakePolicyStore {
	return &fakePolicyStore{policies: make(map[uuid.UUID]Policy)}
}

func (s *fakePolicyStore) Get(_ context.Context, userID uuid.UUID) (Policy, error) {
	p, ok := s.policies[userID]
	if !ok {
		return DefaultPolicy(), nil
	}
	return p, nil
}

func (s *fakePolicyStore) Put(_ context.Context, userID uuid.UUID, p Policy) error {
	s.policies[userID] = p
	return nil
}

func TestScopeOf_RefusesFreeTextAndValidatesSafeScopes(t *testing.T) {
	// Free text refused
	bad := []string{
		"Priya from Acme",
		"someone at company dot com",
		"hello world",
		"not an email",
		"foo@",
		"@domain.com",
		"foo@domain",
		"foo@dom ain.com",
		"",
	}
	for _, b := range bad {
		scope, ok := ScopeOf(Send, b)
		assert.False(t, ok, "ScopeOf(Send, %q) should be refused, got scope %q", b, scope)
	}

	// Email domains extracted cleanly
	scope, ok := ScopeOf(Send, "priya@ycombinator.com")
	require.True(t, ok)
	assert.Equal(t, "domain:ycombinator.com", scope)

	scope, ok = ScopeOf(Send, "Priya Sharma <priya@acme.co.in>")
	require.True(t, ok)
	assert.Equal(t, "domain:acme.co.in", scope)

	// LinkedIn company slug
	scope, ok = ScopeOf(Send, "company:stripe")
	require.True(t, ok)
	assert.Equal(t, "company:stripe", scope)

	// Call contact name
	scope, ok = ScopeOf(Call, "Mom")
	require.True(t, ok)
	assert.Equal(t, "contact:mom", scope)

	// Free text email for call refused
	scope, ok = ScopeOf(Call, "bad\nname")
	assert.False(t, ok)
}

func TestMemory_FiveUneditedApprovalsProduceSuggestion(t *testing.T) {
	store := newFakeMemoryStore()
	polStore := newFakePolicyStore()
	userID := uuid.New()
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)

	var notified []MemoryRow
	mem := &Memory{
		Store:  store,
		Policy: polStore,
		Notify: func(_ context.Context, u uuid.UUID, row MemoryRow) {
			assert.Equal(t, userID, u)
			notified = append(notified, row)
		},
		Now: func() time.Time { return now },
	}

	payload, _ := json.Marshal(map[string]any{
		"channel": "email",
		"to":      "founder1@ycombinator.com",
	})
	approval := &domain.Approval{
		ID:            uuid.New(),
		UserID:        userID,
		ActionType:    domain.AlumniOutreachApprovalAction,
		ActionPayload: payload,
	}

	// 4 approvals: no suggestion yet
	for i := 0; i < 4; i++ {
		mem.OnDecided(context.Background(), approval, true, false)
		assert.Empty(t, notified)
	}

	// 5th unedited approval: triggers suggestion!
	mem.OnDecided(context.Background(), approval, true, false)
	require.Len(t, notified, 1)
	assert.Equal(t, "suggested", notified[0].SuggestionState)
	assert.Equal(t, 5, notified[0].ConsecutiveUnedited)

	suggested, err := store.ListSuggested(context.Background(), userID)
	require.NoError(t, err)
	require.Len(t, suggested, 1)
	assert.Equal(t, "suggested", suggested[0].SuggestionState)
}

func TestMemory_EditResetsStreak(t *testing.T) {
	store := newFakeMemoryStore()
	polStore := newFakePolicyStore()
	userID := uuid.New()
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)

	var notified []MemoryRow
	mem := &Memory{
		Store:  store,
		Policy: polStore,
		Notify: func(_ context.Context, _ uuid.UUID, row MemoryRow) {
			notified = append(notified, row)
		},
		Now: func() time.Time { return now },
	}

	payload, _ := json.Marshal(map[string]any{
		"channel": "email",
		"to":      "founder@stripe.com",
	})
	approval := &domain.Approval{
		ID:            uuid.New(),
		UserID:        userID,
		ActionType:    domain.AlumniOutreachApprovalAction,
		ActionPayload: payload,
	}

	// 4 approvals
	for i := 0; i < 4; i++ {
		mem.OnDecided(context.Background(), approval, true, false)
	}

	// 5th approval was EDITED
	mem.OnDecided(context.Background(), approval, true, true)
	assert.Empty(t, notified, "edited approval must reset streak and not trigger suggestion")

	key := PermissionKey(Action{Class: Send, App: "email"}, "domain:stripe.com")
	row, err := store.Get(context.Background(), userID, key)
	require.NoError(t, err)
	assert.Equal(t, 0, row.ConsecutiveUnedited)
	assert.Equal(t, 1, row.TimesEdited)
	assert.Equal(t, 5, row.TimesApproved)
}

func TestMemory_DenialInLast30DaysBlocksSuggestion(t *testing.T) {
	userID := uuid.New()
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)

	key := "send||email|email|domain:stripe.com"
	row := MemoryRow{
		UserID:              userID,
		Key:                 key,
		Class:               Send,
		ConsecutiveUnedited: 5,
		SuggestionState:     "none",
	}

	// With denial 10 days ago: blocked
	tenDaysAgo := now.Add(-10 * 24 * time.Hour)
	row.LastDeniedAt = &tenDaysAgo
	assert.False(t, ShouldSuggest(row, DefaultPolicy(), now))

	// With denial 31 days ago: allowed
	thirtyOneDaysAgo := now.Add(-31 * 24 * time.Hour)
	row.LastDeniedAt = &thirtyOneDaysAgo
	assert.True(t, ShouldSuggest(row, DefaultPolicy(), now))
}

func TestMemory_DismissSnoozes(t *testing.T) {
	store := newFakeMemoryStore()
	polStore := newFakePolicyStore()
	userID := uuid.New()
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)

	mem := &Memory{
		Store:  store,
		Policy: polStore,
		Now:    func() time.Time { return now },
	}

	key := "send|||email|domain:stripe.com"
	_, _ = store.Record(context.Background(), userID, key, Send, DecisionApproved, now)
	_ = store.SetState(context.Background(), userID, key, "suggested", nil, nil)

	// Snooze for 14 days
	err := mem.Dismiss(context.Background(), userID, key, false)
	require.NoError(t, err)

	row, err := store.Get(context.Background(), userID, key)
	require.NoError(t, err)
	assert.Equal(t, "dismissed", row.SuggestionState)
	require.NotNil(t, row.DismissedUntil)
	assert.True(t, row.DismissedUntil.After(now.Add(13*24*time.Hour)))

	// ShouldSuggest returns false while dismissed
	row.ConsecutiveUnedited = 10
	assert.False(t, ShouldSuggest(row, DefaultPolicy(), now))

	// After 14 days snoozing expires
	assert.True(t, ShouldSuggest(row, DefaultPolicy(), now.Add(15*24*time.Hour)))

	// Permanent ignore
	err = mem.Dismiss(context.Background(), userID, key, true)
	require.NoError(t, err)
	row, err = store.Get(context.Background(), userID, key)
	require.NoError(t, err)
	assert.Equal(t, "dismissed", row.SuggestionState)
	assert.Nil(t, row.DismissedUntil)
	assert.False(t, ShouldSuggest(row, DefaultPolicy(), now.Add(365*24*time.Hour)))
}

func TestMemory_AcceptFromScheduledRefused(t *testing.T) {
	store := newFakeMemoryStore()
	polStore := newFakePolicyStore()
	userID := uuid.New()
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)

	mem := &Memory{
		Store:  store,
		Policy: polStore,
		Now:    func() time.Time { return now },
	}

	key := "send|||email|domain:stripe.com"
	_, _ = store.Record(context.Background(), userID, key, Send, DecisionApproved, now)
	_ = store.SetState(context.Background(), userID, key, "suggested", nil, nil)

	_, err := mem.Accept(context.Background(), userID, key, "scheduled")
	assert.Error(t, err, "accept from scheduled must be refused")
	assert.Contains(t, err.Error(), "scheduled is refused")
}

func TestMemory_AcceptPassesPolicyValidateAndAddsRule(t *testing.T) {
	store := newFakeMemoryStore()
	polStore := newFakePolicyStore()
	userID := uuid.New()
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)

	mem := &Memory{
		Store:  store,
		Policy: polStore,
		Now:    func() time.Time { return now },
	}

	key := "send|||email|domain:stripe.com"
	for i := 0; i < 5; i++ {
		_, _ = store.Record(context.Background(), userID, key, Send, DecisionApproved, now)
	}
	_ = store.SetState(context.Background(), userID, key, "suggested", nil, nil)

	rule, err := mem.Accept(context.Background(), userID, key, "owner_chat")
	require.NoError(t, err)
	assert.Equal(t, Send, rule.Class)
	assert.Equal(t, Auto, rule.Mode)
	assert.Equal(t, "domain:stripe.com", rule.Contact)

	// Verify policy store has rule and policy validates cleanly
	p, err := polStore.Get(context.Background(), userID)
	require.NoError(t, err)
	require.NoError(t, p.Validate(now))

	// Verify AutoApproves matches only its scope
	ruleID, ok, err := mem.AutoApproves(context.Background(), userID, Action{
		Class:   Send,
		App:     "email",
		Contact: "domain:stripe.com",
	}, "domain:stripe.com")
	require.NoError(t, err)
	assert.True(t, ok)
	assert.NotEmpty(t, ruleID)

	// Different domain does not match
	_, ok, err = mem.AutoApproves(context.Background(), userID, Action{
		Class:   Send,
		App:     "email",
		Contact: "domain:other.com",
	}, "domain:other.com")
	require.NoError(t, err)
	assert.False(t, ok)
}

func TestMemory_AutoApproves_EditInvariant(t *testing.T) {
	store := newFakeMemoryStore()
	polStore := newFakePolicyStore()
	userID := uuid.New()
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)

	mem := &Memory{
		Store:  store,
		Policy: polStore,
		Now:    func() time.Time { return now },
	}

	key := "send|||email|domain:stripe.com"
	for i := 0; i < 5; i++ {
		_, _ = store.Record(context.Background(), userID, key, Send, DecisionApproved, now)
	}
	_ = store.SetState(context.Background(), userID, key, "suggested", nil, nil)
	_, err := mem.Accept(context.Background(), userID, key, "owner_chat")
	require.NoError(t, err)

	act := Action{
		Class:   Send,
		App:     "email",
		Contact: "domain:stripe.com",
	}

	// When row has 5 unedited approvals, AutoApproves succeeds
	row, err := store.Get(context.Background(), userID, key)
	require.NoError(t, err)
	row.ConsecutiveUnedited = 5
	store.rows[userID.String()+":"+key] = row

	_, ok, err := mem.AutoApproves(context.Background(), userID, act, "domain:stripe.com")
	require.NoError(t, err)
	assert.True(t, ok)

	// Invariant: If there was an edit (ConsecutiveUnedited < 5), AutoApproves MUST refuse
	row.ConsecutiveUnedited = 4
	store.rows[userID.String()+":"+key] = row

	_, ok, err = mem.AutoApproves(context.Background(), userID, act, "domain:stripe.com")
	require.NoError(t, err)
	assert.False(t, ok, "AutoApproves must refuse when action pattern had an edit within last 5 approvals")
}

func TestScopeOf_CommandAndDirectory(t *testing.T) {
	// Command prefix (first 2 tokens)
	scope, ok := ScopeOf(Submit, "cmd:git status --short")
	assert.True(t, ok)
	assert.Equal(t, "cmd:git status", scope)

	scope, ok = ScopeOf(Read, "cmd:go test ./...")
	assert.True(t, ok)
	assert.Equal(t, "cmd:go test", scope)

	scope, ok = ScopeOf(Read, "cmd:ls")
	assert.True(t, ok)
	assert.Equal(t, "cmd:ls", scope)

	// Directory path root
	scope, ok = ScopeOf(Read, "/home/user/project/main.go")
	assert.True(t, ok)
	assert.Equal(t, "dir:/home/user/project", scope)

	scope, ok = ScopeOf(Read, "dir:/var/log/")
	assert.True(t, ok)
	assert.Equal(t, "dir:/var/log", scope)

	// Root dir "/" is rejected
	_, ok = ScopeOf(Read, "/")
	assert.False(t, ok)
}
