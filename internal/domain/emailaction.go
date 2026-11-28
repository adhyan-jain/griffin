package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/mail"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
)

// EmailActionKey is the task input key for an email action.
const EmailActionKey = "email"

// AttachmentMeta stores metadata about an attached file inside an EmailAction.
type AttachmentMeta struct {
	Name        string `json:"name"`
	ContentType string `json:"content_type"`
	SHA256      string `json:"sha256"`
	Size        int    `json:"size"`
}

// AttachmentRef specifies an attachment by reference only. A model or caller can never pass raw bytes or arbitrary file paths.
type AttachmentRef struct {
	Kind  string    `json:"kind"`            // "resume" | "artifact"
	Focus string    `json:"focus,omitempty"` // for resume: "backend" | "AI/ML" | "software engineering"
	ID    uuid.UUID `json:"id,omitempty"`    // for artifact: owner-scoped Library artifact ID
}

// UnmarshalJSON handles both UUID string and empty string gracefully.
func (a *AttachmentRef) UnmarshalJSON(data []byte) error {
	type Alias AttachmentRef
	aux := &struct {
		ID string `json:"id,omitempty"`
		*Alias
	}{
		Alias: (*Alias)(a),
	}
	if err := json.Unmarshal(data, aux); err != nil {
		return err
	}
	if strings.TrimSpace(aux.ID) != "" {
		id, err := uuid.Parse(strings.TrimSpace(aux.ID))
		if err != nil {
			return fmt.Errorf("invalid attachment id %q: %w", aux.ID, err)
		}
		a.ID = id
	}
	return nil
}

// EmailAction specifies an email to be sent or approved.
type EmailAction struct {
	To           string           `json:"to"`
	Subject      string           `json:"subject"`
	Body         string           `json:"body"`
	TemplateText string           `json:"template_text,omitempty"`
	Attachments  []AttachmentMeta `json:"attachments,omitempty"`
	Refs         []AttachmentRef  `json:"refs,omitempty"`
}

// Validate ensures recipient, subject length (<= 70 chars), and body length (<= 120 words).
func (e *EmailAction) Validate() error {
	e.To = strings.TrimSpace(e.To)
	if e.To == "" {
		return errors.New("email recipient (to) cannot be empty")
	}
	if _, err := mail.ParseAddress(e.To); err != nil {
		return fmt.Errorf("invalid recipient email address %q: %w", e.To, err)
	}
	e.Subject = strings.TrimSpace(e.Subject)
	if e.Subject == "" {
		return errors.New("email subject cannot be empty")
	}
	if utf8.RuneCountInString(e.Subject) > 70 {
		return fmt.Errorf("email subject exceeds 70 characters (%d chars)", utf8.RuneCountInString(e.Subject))
	}
	e.Body = strings.TrimSpace(e.Body)
	if e.Body == "" {
		return errors.New("email body cannot be empty")
	}
	words := len(strings.Fields(e.Body))
	if words > 120 {
		return fmt.Errorf("email body exceeds 120 words (%d words)", words)
	}
	return nil
}

// Digest returns sha256(recipient || "\x00" || subject || "\x00" || body || "\x00" || sorted attachment SHA256s).
func (e *EmailAction) Digest() string {
	shas := make([]string, len(e.Attachments))
	for i, att := range e.Attachments {
		shas[i] = att.SHA256
	}
	return EmailDigest(e.To, e.Subject, e.Body, shas)
}

// ApprovalActionType returns the unique approval key bound to this action's digest.
func (e *EmailAction) ApprovalActionType() string {
	d := e.Digest()
	if len(d) > 32 {
		d = d[:32]
	}
	return HostActionApprovalPrefix + "email:" + d
}

// Summary returns a one-line summary of the email including attached files.
func (e *EmailAction) Summary() string {
	attNote := ""
	if len(e.Attachments) > 0 {
		names := make([]string, len(e.Attachments))
		for i, a := range e.Attachments {
			names[i] = fmt.Sprintf("%s (%s)", a.Name, formatAttachmentBytes(a.Size))
		}
		attNote = fmt.Sprintf(" [Attached: %s]", strings.Join(names, ", "))
	}
	return fmt.Sprintf("Send email to %s: %q%s", e.To, truncateRunes(e.Subject, 60), attNote)
}

func formatAttachmentBytes(b int) string {
	if b < 1024 {
		return fmt.Sprintf("%d B", b)
	}
	if b < 1024*1024 {
		return fmt.Sprintf("%.1f KB", float64(b)/1024)
	}
	return fmt.Sprintf("%.1f MB", float64(b)/(1024*1024))
}

// EmailDigest computes sha256(recipient || "\x00" || subject || "\x00" || body || "\x00" || sorted attachment SHA256s).
func EmailDigest(recipient, subject, body string, attachmentSHAs []string) string {
	sortedSHAs := make([]string, len(attachmentSHAs))
	copy(sortedSHAs, attachmentSHAs)
	sort.Strings(sortedSHAs)

	h := sha256.New()
	h.Write([]byte(strings.ToLower(strings.TrimSpace(recipient))))
	h.Write([]byte{0})
	h.Write([]byte(strings.TrimSpace(subject)))
	h.Write([]byte{0})
	h.Write([]byte(strings.TrimSpace(body)))
	h.Write([]byte{0})
	for _, sha := range sortedSHAs {
		h.Write([]byte(strings.ToLower(strings.TrimSpace(sha))))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// ParseEmailAction reads an EmailAction from a task's input payload.
func ParseEmailAction(raw json.RawMessage) (*EmailAction, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var outer map[string]json.RawMessage
	if err := json.Unmarshal(raw, &outer); err != nil {
		return nil, err
	}
	actRaw, ok := outer[EmailActionKey]
	if !ok || len(actRaw) == 0 {
		// Try parsing root directly
		var direct EmailAction
		if err := json.Unmarshal(raw, &direct); err == nil && direct.To != "" {
			return &direct, nil
		}
		return nil, nil
	}
	var act EmailAction
	if err := json.Unmarshal(actRaw, &act); err != nil {
		return nil, err
	}
	return &act, nil
}
