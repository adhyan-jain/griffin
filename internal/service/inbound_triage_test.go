package service

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/griffin/core/internal/domain"
	"github.com/griffin/core/internal/system1"
)

func TestInboundTriage_FiveClasses(t *testing.T) {
	s1Triage, err := system1.NewTriage()
	if err != nil {
		t.Fatalf("failed to initialize triage: %v", err)
	}

	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	svc := &InboundTriageService{
		Triage: s1Triage,
		Now:    func() time.Time { return now },
	}

	ctx := context.Background()
	userID := uuid.New()

	fixtures := []struct {
		name                 string
		source               string
		pkg                  string
		title                string
		text                 string
		expectedTriageClass  string
		expectedCategory     domain.EventCategory
		expectedActionable   bool
		expectedTriageAction string
		expectDeadline       bool
		expectLink           string
	}{
		{
			name:                 "Positive Interest",
			source:               "email",
			pkg:                  "com.google.android.gm",
			title:                "Interview Invitation: Summer 2027 SDE Intern at Razorpay",
			text:                 "Hi Adhyan, We were impressed by your background and would like to invite you for a 45-minute technical interview with our team. Please select a time slot.",
			expectedTriageClass:  "POSITIVE_INTEREST",
			expectedCategory:     domain.CategoryOpportunity,
			expectedActionable:   true,
			expectedTriageAction: "reply_needed",
		},
		{
			name:                 "Assessment Link with IST Deadline",
			source:               "email",
			pkg:                  "com.google.android.gm",
			title:                "Razorpay Online Coding Assessment Invitation",
			text:                 "Please complete your online technical assessment on HackerRank before November 30, 2026 at 23:59 IST. Link: https://hackerrank.com/test/rzp-4821",
			expectedTriageClass:  "ASSESSMENT_LINK",
			expectedCategory:     domain.CategoryOpportunity,
			expectedActionable:   true,
			expectedTriageAction: "assessment_deadline",
			expectDeadline:       true,
			expectLink:           "https://hackerrank.com/test/rzp-4821",
		},
		{
			name:                 "Rejection",
			source:               "email",
			pkg:                  "com.google.android.gm",
			title:                "Thank you for your interest in Razorpay - Application Update",
			text:                 "Thank you for taking the time to speak with our team. Unfortunately, after careful consideration, we have decided to pursue other candidates.",
			expectedTriageClass:  "REJECTION",
			expectedCategory:     domain.CategoryInformational,
			expectedActionable:   false,
			expectedTriageAction: "rejection",
		},
		{
			name:                 "Out of Office",
			source:               "email",
			pkg:                  "com.google.android.gm",
			title:                "Automatic reply: Out of office",
			text:                 "Thank you for your message. I am currently out of the office on annual leave with limited access to email until Dec 5, 2026.",
			expectedTriageClass:  "OUT_OF_OFFICE",
			expectedCategory:     domain.CategoryInformational,
			expectedActionable:   false,
			expectedTriageAction: "ooo",
		},
		{
			name:                 "Spam",
			source:               "email",
			pkg:                  "com.google.android.gm",
			title:                "Exclusive Webinar: 10x Your Developer Salary in 90 Days!",
			text:                 "Hey engineer, don't miss our secret masterclass on landing US remote tech jobs without leetcode! Click here to claim your VIP seat now.",
			expectedTriageClass:  "SPAM",
			expectedCategory:     domain.CategoryInformational,
			expectedActionable:   false,
			expectedTriageAction: "spam",
		},
	}

	for _, tc := range fixtures {
		t.Run(tc.name, func(t *testing.T) {
			ev, res, err := svc.Ingest(ctx, userID, tc.source, tc.pkg, tc.title, tc.text, nil)
			if err != nil {
				t.Fatalf("ingest failed: %v", err)
			}

			if ev.TriageClass == nil || *ev.TriageClass != tc.expectedTriageClass {
				t.Errorf("expected TriageClass %q, got %v", tc.expectedTriageClass, ev.TriageClass)
			}
			if ev.Category != tc.expectedCategory {
				t.Errorf("expected Category %q, got %q", tc.expectedCategory, ev.Category)
			}
			if ev.Actionable != tc.expectedActionable {
				t.Errorf("expected Actionable %v, got %v", tc.expectedActionable, ev.Actionable)
			}
			if ev.TriageAction != tc.expectedTriageAction {
				t.Errorf("expected TriageAction %q, got %q", tc.expectedTriageAction, ev.TriageAction)
			}

			if tc.expectDeadline {
				if ev.DeadlineAt == nil {
					t.Fatalf("expected non-nil DeadlineAt")
				}
				if len(res.Deadlines) == 0 {
					t.Errorf("expected deadline string in triage result")
				}
			}

			if tc.expectLink != "" {
				found := false
				for _, l := range ev.Links {
					if l == tc.expectLink {
						found = true
						break
					}
				}
				if !found {
					t.Errorf("expected link %q in ev.Links %v", tc.expectLink, ev.Links)
				}
			}
		})
	}
}
