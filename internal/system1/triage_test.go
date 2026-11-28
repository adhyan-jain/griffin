package system1

import (
	"testing"
	"time"
)

func TestTriage_FiveClasses(t *testing.T) {
	triage, err := NewTriage()
	if err != nil {
		t.Fatalf("failed to initialize triage: %v", err)
	}

	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)

	tests := []struct {
		name          string
		subject       string
		body          string
		expectedClass string
	}{
		{
			name:          "Positive Interest",
			subject:       "Interview Invitation: Summer 2027 SDE Intern at Razorpay",
			body:          "Hi Adhyan, We were impressed by your background and would like to invite you for a 45-minute technical interview with our team. Please select a time slot.",
			expectedClass: "POSITIVE_INTEREST",
		},
		{
			name:          "Assessment Link",
			subject:       "Razorpay Online Coding Assessment Invitation",
			body:          "Please complete your online technical assessment on HackerRank before November 30, 2026 at 23:59 IST. Link: https://hackerrank.com/test/rzp-4821",
			expectedClass: "ASSESSMENT_LINK",
		},
		{
			name:          "Rejection",
			subject:       "Thank you for your interest in Razorpay - Application Update",
			body:          "Thank you for taking the time to speak with our team. Unfortunately, after careful consideration, we have decided to pursue other candidates.",
			expectedClass: "REJECTION",
		},
		{
			name:          "Out of Office",
			subject:       "Automatic reply: Out of office",
			body:          "Thank you for your message. I am currently out of the office on annual leave with limited access to email until Dec 5, 2026.",
			expectedClass: "OUT_OF_OFFICE",
		},
		{
			name:          "Spam",
			subject:       "Exclusive Webinar: 10x Your Developer Salary in 90 Days!",
			body:          "Hey engineer, don't miss our secret masterclass on landing US remote tech jobs without leetcode! Click here to claim your VIP seat now.",
			expectedClass: "SPAM",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			res := triage.Classify(tc.subject, tc.body, now)
			if res.Class != tc.expectedClass {
				t.Errorf("expected class %q, got %q (p=%.2f)", tc.expectedClass, res.Class, res.P)
			}
		})
	}
}

func TestTriage_LinkAndDeadlineExtraction(t *testing.T) {
	triage, err := NewTriage()
	if err != nil {
		t.Fatalf("failed to initialize triage: %v", err)
	}

	now := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)

	// 1. Absolute date in IST
	subject1 := "Online Assessment Link - Uber"
	body1 := "Please complete your challenge on Codility before Nov 30, 2026 at 23:59 IST. Link: https://app.codility.com/c/run/UBER-2027"

	res1 := triage.Classify(subject1, body1, now)
	if res1.Class != "ASSESSMENT_LINK" {
		t.Errorf("expected ASSESSMENT_LINK, got %s", res1.Class)
	}
	if len(res1.Links) != 1 || res1.Links[0] != "https://app.codility.com/c/run/UBER-2027" {
		t.Errorf("expected Codility link, got %v", res1.Links)
	}
	if res1.Deadline == nil {
		t.Fatalf("expected parsed deadline, got nil")
	}
	if res1.Deadline.Year() != 2026 || res1.Deadline.Month() != time.November || res1.Deadline.Day() != 30 || res1.Deadline.Hour() != 23 || res1.Deadline.Minute() != 59 {
		t.Errorf("unexpected deadline timestamp: %v", res1.Deadline)
	}

	// 2. Relative hours
	subject2 := "Goldman Sachs Challenge"
	body2 := "Complete the test within 48 hours: https://hackerrank.com/goldman-eval"
	res2 := triage.Classify(subject2, body2, now)
	if len(res2.Links) != 1 || res2.Links[0] != "https://hackerrank.com/goldman-eval" {
		t.Errorf("expected HackerRank link, got %v", res2.Links)
	}
	if res2.Deadline == nil {
		t.Fatalf("expected relative deadline, got nil")
	}
	expectedDeadline := now.Add(48 * time.Hour)
	if !res2.Deadline.Equal(expectedDeadline) {
		t.Errorf("expected deadline %v, got %v", expectedDeadline, res2.Deadline)
	}
}
