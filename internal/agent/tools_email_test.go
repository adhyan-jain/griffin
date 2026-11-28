package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/griffin/core/internal/domain"
	"github.com/griffin/core/internal/mailer"
	"github.com/griffin/core/internal/policy"
	"github.com/griffin/core/internal/service"
)

type fakeMailSender struct {
	sent []struct {
		To      string
		Subject string
		Body    string
		Atts    []mailer.Attachment
	}
}

func (f *fakeMailSender) SendWithAttachments(_ context.Context, to, subject, body string, atts []mailer.Attachment) (*mailer.MailReceipt, error) {
	f.sent = append(f.sent, struct {
		To      string
		Subject string
		Body    string
		Atts    []mailer.Attachment
	}{To: to, Subject: subject, Body: body, Atts: atts})
	return &mailer.MailReceipt{
		ID:        "receipt_test_123",
		Recipient: to,
		Subject:   subject,
		SentAt:    time.Now().UTC(),
		Status:    "DELIVERED",
	}, nil
}

type fakeEmailHolder struct {
	held []*domain.Approval
}

func (f *fakeEmailHolder) HoldAlumniOutreach(_ context.Context, u uuid.UUID, _ string, _ json.RawMessage) (*domain.Approval, error) {
	ap := &domain.Approval{ID: uuid.New(), UserID: u}
	f.held = append(f.held, ap)
	return ap, nil
}

func (f *fakeEmailHolder) HoldAgentAction(_ context.Context, u uuid.UUID, actionType, summary string, payload []byte) (*domain.Approval, error) {
	ap := &domain.Approval{
		ID:            uuid.New(),
		UserID:        u,
		ActionType:    actionType,
		Summary:       summary,
		ActionPayload: payload,
		Status:        domain.ApprovalStatusPending,
	}
	f.held = append(f.held, ap)
	return ap, nil
}

func (f *fakeEmailHolder) RecordAutoApprovedAction(_ context.Context, u uuid.UUID, actionType, summary string, payload []byte, ruleID string) (*domain.Approval, error) {
	reason := "auto-rule: " + ruleID
	ap := &domain.Approval{
		ID:             uuid.New(),
		UserID:         u,
		ActionType:     actionType,
		Summary:        summary,
		ActionPayload:  payload,
		Status:         domain.ApprovalStatusApproved,
		DecisionReason: &reason,
	}
	f.held = append(f.held, ap)
	return ap, nil
}

func setupTestResumeDir(t *testing.T) map[string]string {
	t.Helper()
	dir := t.TempDir()
	backend := filepath.Join(dir, "Adhyan_Jain_Resume_Backend.pdf")
	aiml := filepath.Join(dir, "Adhyan_Jain_Resume_AI_ML.pdf")
	swe := filepath.Join(dir, "Adhyan_Jain_Resume_SDE.pdf")
	_ = os.WriteFile(backend, []byte("%PDF-1.4 test backend resume"), 0o644)
	_ = os.WriteFile(aiml, []byte("%PDF-1.4 test aiml resume"), 0o644)
	_ = os.WriteFile(swe, []byte("%PDF-1.4 test swe resume"), 0o644)
	return map[string]string{
		"backend":              backend,
		"AI/ML":                aiml,
		"software engineering": swe,
	}
}

func TestSendEmailToolDirectInOwnerChat(t *testing.T) {
	resumes := setupTestResumeDir(t)
	sender := &fakeMailSender{}
	holder := &fakeEmailHolder{}
	resolver := &service.AttachmentResolver{ResumeFiles: resumes}

	m := MoreDeps{
		Mailer:             sender,
		Holder:             holder,
		AttachmentResolver: resolver,
	}
	tool := sendEmailTool(m)

	args := json.RawMessage(`{
		"to": "recruiter@acme.com",
		"subject": "Summer 2027 Backend Internship",
		"body": "Hi, I am interested in backend roles. Please find my resume attached.",
		"attachments": [{"kind": "resume", "focus": "backend"}]
	}`)

	payload, summary, err := tool.Prepare(args)
	if err != nil {
		t.Fatalf("prepare failed: %v", err)
	}
	if !strings.Contains(summary, "recruiter@acme.com") {
		t.Errorf("summary missing recipient: %s", summary)
	}

	userID := uuid.New()
	done, err := tool.Exec(context.Background(), userID, payload)
	if err != nil {
		t.Fatalf("exec failed: %v", err)
	}
	if !strings.Contains(done, "Sent email to recruiter@acme.com") {
		t.Errorf("done missing confirmation: %s", done)
	}
	if len(sender.sent) != 1 {
		t.Fatalf("expected 1 sent email, got %d", len(sender.sent))
	}
	if len(sender.sent[0].Atts) != 1 || sender.sent[0].Atts[0].Name != "Adhyan_Jain_Resume_Backend.pdf" {
		t.Errorf("unexpected attachment: %+v", sender.sent[0].Atts)
	}
}

func TestDraftEmailToolCreatesApproval(t *testing.T) {
	resumes := setupTestResumeDir(t)
	sender := &fakeMailSender{}
	holder := &fakeEmailHolder{}
	resolver := &service.AttachmentResolver{ResumeFiles: resumes}

	m := MoreDeps{
		Mailer:             sender,
		Holder:             holder,
		AttachmentResolver: resolver,
	}
	tool := draftEmailTool(m)

	args := json.RawMessage(`{
		"to": "founder@startup.io",
		"subject": "Engineering Role",
		"body": "Hi, loved the launch. Sharing my resume.",
		"template_text": "Base template text.",
		"attachments": [{"kind": "resume", "focus": "software engineering"}]
	}`)

	call := &Call{UserID: uuid.New(), Origin: OriginOwnerChat, conv: &Conversation{ID: uuid.New()}}
	out, err := tool.Run(context.Background(), call, args)
	if err != nil {
		t.Fatalf("run draft_email failed: %v", err)
	}
	if !strings.Contains(out.Text, "Approvals page") {
		t.Errorf("expected Approvals page notice, got %s", out.Text)
	}
	if len(holder.held) != 1 {
		t.Fatalf("expected 1 held approval, got %d", len(holder.held))
	}
	held := holder.held[0]
	if held.ActionType != "send_email" {
		t.Errorf("expected actionType send_email, got %s", held.ActionType)
	}

	var p map[string]any
	if err := json.Unmarshal(held.ActionPayload, &p); err != nil {
		t.Fatalf("unmarshal held payload: %v", err)
	}
	if p["digest"] == "" || p["digest"] == nil {
		t.Errorf("missing digest on held payload: %+v", p)
	}
}

func TestSendEmailToolDigestTamperRejection(t *testing.T) {
	resumes := setupTestResumeDir(t)
	sender := &fakeMailSender{}
	holder := &fakeEmailHolder{}
	resolver := &service.AttachmentResolver{ResumeFiles: resumes}

	m := MoreDeps{
		Mailer:             sender,
		Holder:             holder,
		AttachmentResolver: resolver,
	}
	tool := sendEmailTool(m)

	args := json.RawMessage(`{
		"to": "cto@company.com",
		"subject": "Inquiry",
		"body": "Original body text.",
		"attachments": [{"kind": "resume", "focus": "backend"}]
	}`)

	payload, _, err := tool.Prepare(args)
	if err != nil {
		t.Fatalf("prepare failed: %v", err)
	}

	// Tamper with the body inside the payload without recomputing the digest
	var data map[string]any
	_ = json.Unmarshal(payload, &data)
	emailMap := data["email"].(map[string]any)
	emailMap["body"] = "Tampered body text!"
	data["body"] = "Tampered body text!"
	tamperedPayload, _ := json.Marshal(data)

	_, err = tool.Exec(context.Background(), uuid.New(), tamperedPayload)
	if err == nil {
		t.Fatal("expected error on tampered digest, got nil")
	}
	if !strings.Contains(err.Error(), "digest mismatch") {
		t.Errorf("expected digest mismatch error, got: %v", err)
	}
}

func TestSendEmailToolAttachmentTamperRejection(t *testing.T) {
	resumes := setupTestResumeDir(t)
	sender := &fakeMailSender{}
	holder := &fakeEmailHolder{}
	resolver := &service.AttachmentResolver{ResumeFiles: resumes}

	m := MoreDeps{
		Mailer:             sender,
		Holder:             holder,
		AttachmentResolver: resolver,
	}
	tool := sendEmailTool(m)

	args := json.RawMessage(`{
		"to": "cto@company.com",
		"subject": "Inquiry",
		"body": "Original body text.",
		"attachments": [{"kind": "resume", "focus": "backend"}]
	}`)

	payload, _, err := tool.Prepare(args)
	if err != nil {
		t.Fatalf("prepare failed: %v", err)
	}

	// Now modify the resume file on disk so its checksum changes
	_ = os.WriteFile(resumes["backend"], []byte("MODIFIED RESUME BYTES (tampered file)"), 0o644)

	_, err = tool.Exec(context.Background(), uuid.New(), payload)
	if err == nil {
		t.Fatal("expected error on swapped/tampered attachment checksum, got nil")
	}
	if !strings.Contains(err.Error(), "checksum mismatch") && !strings.Contains(err.Error(), "swapping the attachment voids the approval") {
		t.Errorf("expected checksum mismatch error, got: %v", err)
	}
}

func TestSendEmailToolScopeAndPermissionKey(t *testing.T) {
	scope, ok := policy.ScopeOf(policy.Send, "recruiter@trustedcorp.com")
	if !ok || scope != "domain:trustedcorp.com" {
		t.Fatalf("expected domain:trustedcorp.com, got %q (ok=%v)", scope, ok)
	}

	act := policy.Action{Class: policy.Send, App: "gmail"}
	key := policy.PermissionKey(act, scope)
	if key != "send|||gmail|domain:trustedcorp.com" {
		t.Fatalf("expected send|||gmail|domain:trustedcorp.com, got %q", key)
	}
}
