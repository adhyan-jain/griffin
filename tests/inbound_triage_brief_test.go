package tests

import (
	"context"
	"testing"
	"time"

	"github.com/griffin/core/internal/repository"
	"github.com/griffin/core/internal/service"
	"github.com/griffin/core/internal/system1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestInboundTriageAndBriefIntegration(t *testing.T) {
	env := SetupTestEnv(t)
	defer env.Teardown()
	ctx := context.Background()

	u := CreateTestUser(t, env.DB, "triage-owner@example.com")
	other := CreateTestUser(t, env.DB, "triage-other@example.com")

	now := time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC)
	s1Triage, err := system1.NewTriage()
	require.NoError(t, err)

	inboundRepo := repository.NewInboundEventRepository(env.DB.Pool)
	svc := &service.InboundTriageService{
		Events: inboundRepo,
		Triage: s1Triage,
		Now:    func() time.Time { return now },
	}

	// 1. Ingest 5 events for owner
	// Positive Interest
	ev1, res1, err := svc.Ingest(ctx, u, "email", "com.google.android.gm",
		"Interview Invitation: Summer 2027 SDE Intern at Razorpay",
		"Hi Adhyan, We were impressed by your background and would like to invite you for a 45-minute technical interview with our team. Please select a time slot.",
		nil,
	)
	require.NoError(t, err)
	assert.Equal(t, "POSITIVE_INTEREST", *ev1.TriageClass)
	assert.True(t, res1.Actionable)
	assert.Equal(t, "reply_needed", res1.TriageAction)

	// Assessment Link
	ev2, res2, err := svc.Ingest(ctx, u, "email", "com.google.android.gm",
		"Razorpay Online Coding Assessment Invitation",
		"Please complete your online technical assessment on HackerRank before November 30, 2026 at 23:59 IST. Link: https://hackerrank.com/test/rzp-4821",
		nil,
	)
	require.NoError(t, err)
	assert.Equal(t, "ASSESSMENT_LINK", *ev2.TriageClass)
	assert.True(t, res2.Actionable)
	assert.Equal(t, "assessment_deadline", res2.TriageAction)
	require.NotNil(t, ev2.DeadlineAt)
	assert.Contains(t, ev2.Links, "https://hackerrank.com/test/rzp-4821")

	// Rejection
	ev3, res3, err := svc.Ingest(ctx, u, "email", "com.google.android.gm",
		"Thank you for your interest in Razorpay - Application Update",
		"Thank you for taking the time to speak with our team. Unfortunately, after careful consideration, we have decided to pursue other candidates.",
		nil,
	)
	require.NoError(t, err)
	assert.Equal(t, "REJECTION", *ev3.TriageClass)
	assert.False(t, res3.Actionable)

	// Out of Office
	ev4, res4, err := svc.Ingest(ctx, u, "email", "com.google.android.gm",
		"Automatic reply: Out of office",
		"Thank you for your message. I am currently out of the office on annual leave with limited access to email until Dec 5, 2026.",
		nil,
	)
	require.NoError(t, err)
	assert.Equal(t, "OUT_OF_OFFICE", *ev4.TriageClass)
	assert.False(t, res4.Actionable)

	// Spam
	ev5, res5, err := svc.Ingest(ctx, u, "email", "com.google.android.gm",
		"Exclusive Webinar: 10x Your Developer Salary in 90 Days!",
		"Hey engineer, don't miss our secret masterclass on landing US remote tech jobs without leetcode! Click here to claim your VIP seat now.",
		nil,
	)
	require.NoError(t, err)
	assert.Equal(t, "SPAM", *ev5.TriageClass)
	assert.False(t, res5.Actionable)

	// Ingest for other user to test tenant isolation
	_, _, err = svc.Ingest(ctx, other, "email", "com.google.android.gm",
		"Secret Other User Offer",
		"This belongs strictly to the other user and should never leak.",
		nil,
	)
	require.NoError(t, err)

	// 2. Verify Database records
	var count int
	err = env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM inbound_events WHERE user_id = $1", u).Scan(&count)
	require.NoError(t, err)
	assert.Equal(t, 5, count)

	var class string
	var dAt time.Time
	err = env.DB.Pool.QueryRow(ctx, "SELECT triage_class, deadline_at FROM inbound_events WHERE id = $1", ev2.ID).Scan(&class, &dAt)
	require.NoError(t, err)
	assert.Equal(t, "ASSESSMENT_LINK", class)
	loc, _ := time.LoadLocation("Asia/Kolkata")
	assert.Equal(t, 2026, dAt.In(loc).Year())
	assert.Equal(t, time.November, dAt.In(loc).Month())
	assert.Equal(t, 30, dAt.In(loc).Day())
	assert.Equal(t, 23, dAt.In(loc).Hour())
	assert.Equal(t, 59, dAt.In(loc).Minute())

	// 3. Build Brief and verify "Replies needing you" and "Deadlines in IST"
	reportRepo := repository.NewReportRepository(env.DB.Pool)
	briefer := &service.Briefer{
		Sources: reportRepo,
		Now:     func() time.Time { return now },
	}

	brief, err := briefer.Build(ctx, u)
	require.NoError(t, err)

	assert.False(t, brief.Empty)
	assert.NotEmpty(t, brief.RepliesNeedingYou)
	assert.NotEmpty(t, brief.Deadlines)

	// Check that positive interest reply appears
	foundReply := false
	for _, r := range brief.RepliesNeedingYou {
		if assert.ObjectsAreEqual(true, len(r) > 0) && (assert.ObjectsAreEqual(true, stringContains(r, "Razorpay")) || stringContains(r, "Interview Invitation")) {
			foundReply = true
			break
		}
	}
	assert.True(t, foundReply, "expected positive interest reply in RepliesNeedingYou: %v", brief.RepliesNeedingYou)

	// Check that deadline appears with IST formatting and HackerRank link
	foundDeadline := false
	for _, d := range brief.Deadlines {
		if stringContains(d, "30 Nov 2026 23:59 IST") && stringContains(d, "hackerrank.com") {
			foundDeadline = true
			break
		}
	}
	assert.True(t, foundDeadline, "expected assessment deadline in IST with link in Deadlines: %v", brief.Deadlines)

	// Ensure other user's events never leaked into brief
	assert.NotContains(t, brief.Text, "Secret Other User Offer")
	for _, p := range brief.Plan {
		assert.NotContains(t, p, "Secret Other User Offer")
	}
}

func stringContains(s, substr string) bool {
	return len(s) >= len(substr) && (s == substr || (len(substr) > 0 && searchSubstr(s, substr)))
}

func searchSubstr(s, substr string) bool {
	for i := 0; i+len(substr) <= len(s); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}
