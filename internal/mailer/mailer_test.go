package mailer

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"io"
	"mime"
	"mime/multipart"
	"net/mail"
	"strings"
	"testing"
)

func TestNewAttachment(t *testing.T) {
	data := []byte("%PDF-1.4 sample pdf content")
	att, err := NewAttachment("Resume.pdf", "application/pdf", data)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if att.Name != "Resume.pdf" {
		t.Errorf("att.Name = %q, want %q", att.Name, "Resume.pdf")
	}
	expectedHash := sha256.Sum256(data)
	if att.SHA256 != hex.EncodeToString(expectedHash[:]) {
		t.Errorf("att.SHA256 = %q, want %q", att.SHA256, hex.EncodeToString(expectedHash[:]))
	}

	// Unsupported type
	if _, err := NewAttachment("test.exe", "application/x-msdownload", data); err == nil {
		t.Errorf("expected error for unsupported content type")
	}

	// Empty name
	if _, err := NewAttachment("", "application/pdf", data); err == nil {
		t.Errorf("expected error for empty name")
	}

	// Exceeds 8 MB
	large := make([]byte, MaxSingleAttachmentSize+1)
	if _, err := NewAttachment("large.pdf", "application/pdf", large); err == nil {
		t.Errorf("expected error for size exceeding 8 MB")
	}
}

func TestBuildMIMEMessage_MultipartGolden(t *testing.T) {
	from := "Adhyan Jain <adhyanjain2006@gmail.com>"
	to := "priya@acme.example"
	subject := "SDE internship referral: Adhyan Jain"
	body := "Hi Priya,\n\nI built ComputeHive and attached my resume.\n\nBest,\nAdhyan"

	pdfData := []byte("%PDF-1.4 fake resume content for unit testing")
	att, err := NewAttachment("Adhyan_Jain_Resume.pdf", "application/pdf", pdfData)
	if err != nil {
		t.Fatalf("NewAttachment failed: %v", err)
	}

	raw, err := BuildMIMEMessage(from, to, subject, body, []Attachment{att})
	if err != nil {
		t.Fatalf("BuildMIMEMessage failed: %v", err)
	}

	// Parse with standard Go net/mail and mime/multipart
	msg, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("ReadMessage failed: %v", err)
	}

	if msg.Header.Get("From") != from {
		t.Errorf("From = %q, want %q", msg.Header.Get("From"), from)
	}
	if msg.Header.Get("To") != to {
		t.Errorf("To = %q, want %q", msg.Header.Get("To"), to)
	}

	contentType := msg.Header.Get("Content-Type")
	mediaType, params, err := mime.ParseMediaType(contentType)
	if err != nil {
		t.Fatalf("ParseMediaType failed: %v", err)
	}
	if mediaType != "multipart/mixed" {
		t.Fatalf("mediaType = %q, want multipart/mixed", mediaType)
	}

	mr := multipart.NewReader(msg.Body, params["boundary"])

	// Part 1: body text
	p1, err := mr.NextPart()
	if err != nil {
		t.Fatalf("NextPart 1 failed: %v", err)
	}
	p1Bytes, _ := io.ReadAll(p1)
	if !strings.Contains(string(p1Bytes), "ComputeHive") {
		t.Errorf("Part 1 does not contain body: %s", string(p1Bytes))
	}

	// Part 2: attachment
	p2, err := mr.NextPart()
	if err != nil {
		t.Fatalf("NextPart 2 failed: %v", err)
	}
	p2Decoded, err := io.ReadAll(base64.NewDecoder(base64.StdEncoding, p2))
	if err != nil {
		t.Fatalf("Base64 decode failed: %v", err)
	}
	if !bytes.Equal(p2Decoded, pdfData) {
		t.Errorf("attachment content decoded = %q, want %q", string(p2Decoded), string(pdfData))
	}
}

func TestMailer_SendWithAttachments_StagedOutbox(t *testing.T) {
	tmpDir := t.TempDir()
	m := NewMailer(MailConfig{
		From: "Adhyan <test@example.com>",
	}, tmpDir)

	att, err := NewAttachment("sample.pdf", "application/pdf", []byte("pdf data"))
	if err != nil {
		t.Fatalf("NewAttachment failed: %v", err)
	}

	receipt, err := m.SendWithAttachments(context.Background(), "target@example.com", "Subject", "Body", []Attachment{att})
	if err != nil {
		t.Fatalf("SendWithAttachments failed: %v", err)
	}

	if receipt.Status != "SENT_RECEIPT_LOGGED" {
		t.Errorf("Status = %q, want SENT_RECEIPT_LOGGED", receipt.Status)
	}
	if len(receipt.Attachments) != 1 {
		t.Errorf("len(receipt.Attachments) = %d, want 1", len(receipt.Attachments))
	}
}
