package domain

import (
	"testing"
)

func TestEmailDigest_BindsRecipientSubjectBodyAndAttachments(t *testing.T) {
	to := "priya@acme.example"
	subject := "SDE referral: Adhyan Jain"
	body := "Hi Priya, please consider referring me. Best, Adhyan"
	shaResumeA := "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
	shaResumeB := "a591a6d40bf420404a011733cfb7b190d62c65bf0bcda32b57b277d9ad9f146e"

	d1 := EmailDigest(to, subject, body, []string{shaResumeA})
	d2 := EmailDigest(to, subject, body, []string{shaResumeB})
	if d1 == d2 {
		t.Fatalf("swapping attachment must change the digest: %s vs %s", d1, d2)
	}

	// Case insensitivity of recipient
	dUpper := EmailDigest("PRIYA@ACME.EXAMPLE", subject, body, []string{shaResumeA})
	if d1 != dUpper {
		t.Errorf("recipient casing must not change digest: %s vs %s", d1, dUpper)
	}

	// Editing body changes digest
	dEdited := EmailDigest(to, subject, body+" (edited)", []string{shaResumeA})
	if d1 == dEdited {
		t.Errorf("editing body must change digest")
	}

	// Attachment order does not change digest (sorted)
	dMulti1 := EmailDigest(to, subject, body, []string{shaResumeA, shaResumeB})
	dMulti2 := EmailDigest(to, subject, body, []string{shaResumeB, shaResumeA})
	if dMulti1 != dMulti2 {
		t.Errorf("attachment order must not change digest (must be sorted): %s vs %s", dMulti1, dMulti2)
	}
}

func TestEmailAction_Validation(t *testing.T) {
	good := &EmailAction{
		To:      "hr@company.com",
		Subject: "Referral Request",
		Body:    "Short body under 120 words.",
	}
	if err := good.Validate(); err != nil {
		t.Fatalf("unexpected validation error: %v", err)
	}

	// Empty recipient
	badTo := &EmailAction{To: "", Subject: "Sub", Body: "Text"}
	if err := badTo.Validate(); err == nil {
		t.Errorf("expected error for empty recipient")
	}

	// Subject > 70 runes
	badSub := &EmailAction{
		To:      "hr@company.com",
		Subject: "This is an extremely long subject line that definitely exceeds seventy characters in total length",
		Body:    "Body",
	}
	if err := badSub.Validate(); err == nil {
		t.Errorf("expected error for long subject")
	}

	// Body > 120 words
	longBody := ""
	for i := 0; i < 125; i++ {
		longBody += "word "
	}
	badBody := &EmailAction{
		To:      "hr@company.com",
		Subject: "Subject",
		Body:    longBody,
	}
	if err := badBody.Validate(); err == nil {
		t.Errorf("expected error for body > 120 words")
	}
}
