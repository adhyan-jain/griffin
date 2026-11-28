package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"github.com/griffin/core/internal/domain"
	"github.com/griffin/core/internal/mailer"
	"github.com/griffin/core/internal/service"
)

type emailToolArgs struct {
	To           string                 `json:"to"`
	Subject      string                 `json:"subject"`
	Body         string                 `json:"body"`
	TemplateText string                 `json:"template_text,omitempty"`
	Attachments  []domain.AttachmentRef `json:"attachments,omitempty"`
}

func emailToolSchema() map[string]any {
	return obj(map[string]any{
		"to":            str("recipient email address"),
		"subject":       str("subject line (at most 70 characters)"),
		"body":          str("message body (at most 120 words)"),
		"template_text": str("base template text, if drafted from a template"),
		"attachments": map[string]any{
			"type":        "array",
			"description": "files to attach by reference only: resume or library artifact",
			"items": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"kind":  str("kind of attachment: resume or artifact"),
					"focus": str("for resume: backend, AI/ML, or software engineering"),
					"id":    str("for artifact: UUID of the library artifact"),
				},
				"required": []string{"kind"},
			},
		},
	}, "to", "subject", "body")
}

func sendEmailTool(m MoreDeps) *Tool {
	return &Tool{
		Name: "send_email",
		Description: "Send an email with optional attachments (resume or library artifact). In chat with the owner it sends directly; " +
			"when scheduled it waits for approval unless covered by an auto-approval rule.",
		Effect: EffectExternal,
		Schema: emailToolSchema(),
		Prepare: func(raw json.RawMessage) (json.RawMessage, string, error) {
			var a emailToolArgs
			if err := decode(raw, &a); err != nil {
				return nil, "", err
			}
			act := domain.EmailAction{
				To:           strings.TrimSpace(a.To),
				Subject:      strings.TrimSpace(a.Subject),
				Body:         strings.TrimSpace(a.Body),
				TemplateText: strings.TrimSpace(a.TemplateText),
				Refs:         a.Attachments,
			}
			if err := act.Validate(); err != nil {
				return nil, "", err
			}
			res := m.AttachmentResolver
			if res == nil {
				res = service.NewAttachmentResolver(nil, nil)
			}
			if len(a.Attachments) > 0 {
				resolved, err := res.ResolveAll(context.Background(), uuid.Nil, a.Attachments)
				if err != nil {
					return nil, "", err
				}
				for _, att := range resolved {
					act.Attachments = append(act.Attachments, domain.AttachmentMeta{
						Name:        att.Name,
						ContentType: att.ContentType,
						SHA256:      att.SHA256,
						Size:        att.Size,
					})
				}
			}
			digest := act.Digest()
			payload, err := json.Marshal(map[string]any{
				"email":         act,
				"to":            act.To,
				"subject":       act.Subject,
				"body":          act.Body,
				"text":          act.Body,
				"template_text": act.TemplateText,
				"digest":        digest,
				"attachments":   act.Attachments,
				"refs":          act.Refs,
			})
			if err != nil {
				return nil, "", err
			}
			return payload, act.Summary(), nil
		},
		Exec: func(ctx context.Context, user uuid.UUID, payload json.RawMessage) (string, error) {
			act, err := domain.ParseEmailAction(payload)
			if err != nil {
				return "", err
			}
			if act == nil {
				return "", errors.New("invalid email payload")
			}
			if err := act.Validate(); err != nil {
				return "", err
			}

			// Verify digest binding
			var stored map[string]any
			if err := json.Unmarshal(payload, &stored); err == nil && stored != nil {
				if d, ok := stored["digest"].(string); ok && d != "" {
					if d != act.Digest() {
						return "", errors.New("email digest mismatch: approval binding has been tampered with or modified without re-approval")
					}
				}
			}

			if m.Mailer == nil {
				return "", errors.New("mailer service not configured")
			}

			var atts []mailer.Attachment
			if len(act.Refs) > 0 {
				res := m.AttachmentResolver
				if res == nil {
					res = service.NewAttachmentResolver(nil, nil)
				}
				resolved, err := res.ResolveAll(ctx, user, act.Refs)
				if err != nil {
					return "", err
				}
				if len(resolved) != len(act.Attachments) {
					return "", fmt.Errorf("attachment count mismatch: expected %d, got %d", len(act.Attachments), len(resolved))
				}
				for i, r := range resolved {
					if r.SHA256 != act.Attachments[i].SHA256 {
						return "", fmt.Errorf("attachment %q checksum mismatch: expected %s, got %s (swapping the attachment voids the approval)", r.Name, act.Attachments[i].SHA256, r.SHA256)
					}
				}
				atts = resolved
			}

			receipt, err := m.Mailer.SendWithAttachments(ctx, act.To, act.Subject, act.Body, atts)
			if err != nil {
				return "", fmt.Errorf("send email: %w", err)
			}
			return fmt.Sprintf("Sent email to %s: %q (receipt: %s)", act.To, act.Subject, receipt.ID), nil
		},
	}
}

func draftEmailTool(m MoreDeps) *Tool {
	return &Tool{
		Name: "draft_email",
		Description: "Create a draft email with optional attachments (resume or library artifact) and put it on the Approvals page for review. " +
			"This sends nothing; the owner reviews, edits, and approves it.",
		Effect: EffectInternal,
		Schema: emailToolSchema(),
		Run: func(ctx context.Context, c *Call, raw json.RawMessage) (Output, error) {
			var a emailToolArgs
			if err := decode(raw, &a); err != nil {
				return Output{}, err
			}
			act := domain.EmailAction{
				To:           strings.TrimSpace(a.To),
				Subject:      strings.TrimSpace(a.Subject),
				Body:         strings.TrimSpace(a.Body),
				TemplateText: strings.TrimSpace(a.TemplateText),
				Refs:         a.Attachments,
			}
			if err := act.Validate(); err != nil {
				return Output{}, err
			}

			res := m.AttachmentResolver
			if res == nil {
				res = service.NewAttachmentResolver(nil, nil)
			}
			if len(a.Attachments) > 0 {
				resolved, err := res.ResolveAll(ctx, c.UserID, a.Attachments)
				if err != nil {
					return Output{}, err
				}
				for _, att := range resolved {
					act.Attachments = append(act.Attachments, domain.AttachmentMeta{
						Name:        att.Name,
						ContentType: att.ContentType,
						SHA256:      att.SHA256,
						Size:        att.Size,
					})
				}
			}

			digest := act.Digest()
			payload, err := json.Marshal(map[string]any{
				"email":         act,
				"to":            act.To,
				"subject":       act.Subject,
				"body":          act.Body,
				"text":          act.Body,
				"template_text": act.TemplateText,
				"digest":        digest,
				"attachments":   act.Attachments,
				"refs":          act.Refs,
			})
			if err != nil {
				return Output{}, err
			}

			var holder ActionHolder
			if m.ActionHolder != nil {
				holder = m.ActionHolder
			} else if m.Holder != nil {
				holder = m.Holder
			}
			if holder == nil {
				return Output{}, errors.New("approvals service not configured")
			}

			ap, err := holder.HoldAgentAction(ctx, c.UserID, "send_email", act.Summary(), payload)
			if err != nil {
				return Output{}, fmt.Errorf("hold email approval: %w", err)
			}

			return Output{
				Text:    fmt.Sprintf("The draft email to %s is on the Approvals page (approval %s). Nothing was sent; approve it to send.", act.To, ap.ID),
				Summary: fmt.Sprintf("Drafted email to %s: %q", act.To, act.Subject),
				IDs:     []string{ap.ID.String()},
			}, nil
		},
	}
}
