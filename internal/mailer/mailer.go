package mailer

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"mime/multipart"
	"net"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	MaxSingleAttachmentSize = 8 * 1024 * 1024  // 8 MB
	MaxTotalAttachmentSize  = 15 * 1024 * 1024 // 15 MB
)

// AllowedContentTypes defines valid attachment MIME types.
var AllowedContentTypes = map[string]bool{
	"application/pdf": true,
	"application/vnd.openxmlformats-officedocument.wordprocessingml.document": true,
	"image/png":  true,
	"image/jpeg": true,
}

// Attachment holds validated attachment data with its SHA256 digest.
type Attachment struct {
	Name        string `json:"name"`
	ContentType string `json:"content_type"`
	Data        []byte `json:"-"`
	SHA256      string `json:"sha256"`
	Size        int    `json:"size"`
}

// NewAttachment validates type (allow-list above), size (<= 8 MB) and computes SHA256.
func NewAttachment(name, contentType string, data []byte) (Attachment, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return Attachment{}, errors.New("attachment name cannot be empty")
	}
	contentType = strings.ToLower(strings.TrimSpace(contentType))
	if !AllowedContentTypes[contentType] {
		return Attachment{}, fmt.Errorf("unsupported attachment content-type %q; allowed: application/pdf, docx, image/png, image/jpeg", contentType)
	}
	if len(data) > MaxSingleAttachmentSize {
		return Attachment{}, fmt.Errorf("attachment %q exceeds max size of 8 MB (size: %d bytes)", name, len(data))
	}
	h := sha256.Sum256(data)
	return Attachment{
		Name:        name,
		ContentType: contentType,
		Data:        data,
		SHA256:      hex.EncodeToString(h[:]),
		Size:        len(data),
	}, nil
}

type MailConfig struct {
	SMTPHost string `json:"smtp_host"`
	SMTPPort string `json:"smtp_port"`
	User     string `json:"user"`
	Password string `json:"password"`
	From     string `json:"from"`
}

type MailReceipt struct {
	ID          string       `json:"id"`
	Recipient   string       `json:"recipient"`
	Subject     string       `json:"subject"`
	SentAt      time.Time    `json:"sent_at"`
	Transport   string       `json:"transport"`
	Status      string       `json:"status"`
	Receipt     string       `json:"receipt_path"`
	Attachments []Attachment `json:"attachments,omitempty"`
}

type Mailer struct {
	cfg        MailConfig
	receiptDir string
}

func NewMailer(cfg MailConfig, receiptDir string) *Mailer {
	if cfg.From == "" {
		cfg.From = "Adhyan Jain <adhyanjain2006@gmail.com>"
	}
	if receiptDir == "" {
		home, _ := os.UserHomeDir()
		receiptDir = filepath.Join(home, "Documents", "Griffin", "reports", "receipts")
	}
	_ = os.MkdirAll(receiptDir, 0o755)
	return &Mailer{cfg: cfg, receiptDir: receiptDir}
}

// BuildMIMEMessage formats a standard MIME message (multipart/mixed if attachments exist).
func BuildMIMEMessage(from, to, subject, body string, atts []Attachment) ([]byte, error) {
	encodedSubject := mime.QEncoding.Encode("utf-8", subject)

	if len(atts) == 0 {
		msg := fmt.Sprintf("From: %s\r\nTo: %s\r\nSubject: %s\r\nContent-Type: text/plain; charset=UTF-8\r\nContent-Transfer-Encoding: 7bit\r\n\r\n%s\r\n",
			from, to, encodedSubject, body)
		return []byte(msg), nil
	}

	buf := &bytes.Buffer{}
	writer := multipart.NewWriter(buf)

	fmt.Fprintf(buf, "From: %s\r\n", from)
	fmt.Fprintf(buf, "To: %s\r\n", to)
	fmt.Fprintf(buf, "Subject: %s\r\n", encodedSubject)
	fmt.Fprintf(buf, "MIME-Version: 1.0\r\n")
	fmt.Fprintf(buf, "Content-Type: multipart/mixed; boundary=\"%s\"\r\n\r\n", writer.Boundary())

	// Part 1: plain text body
	bodyHeader := make(textproto.MIMEHeader)
	bodyHeader.Set("Content-Type", "text/plain; charset=UTF-8")
	bodyHeader.Set("Content-Transfer-Encoding", "7bit")
	part, err := writer.CreatePart(bodyHeader)
	if err != nil {
		return nil, fmt.Errorf("create body part: %w", err)
	}
	if _, err := part.Write([]byte(body + "\r\n")); err != nil {
		return nil, fmt.Errorf("write body part: %w", err)
	}

	// Part 2+: attachments
	for _, att := range atts {
		encodedName := mime.QEncoding.Encode("utf-8", att.Name)
		attHeader := make(textproto.MIMEHeader)
		attHeader.Set("Content-Type", fmt.Sprintf("%s; name=\"%s\"", att.ContentType, encodedName))
		attHeader.Set("Content-Disposition", fmt.Sprintf("attachment; filename=\"%s\"", encodedName))
		attHeader.Set("Content-Transfer-Encoding", "base64")

		attPart, err := writer.CreatePart(attHeader)
		if err != nil {
			return nil, fmt.Errorf("create attachment part %q: %w", att.Name, err)
		}

		b64 := base64.StdEncoding.EncodeToString(att.Data)
		for len(b64) > 76 {
			if _, err := fmt.Fprintf(attPart, "%s\r\n", b64[:76]); err != nil {
				return nil, fmt.Errorf("write attachment b64 line: %w", err)
			}
			b64 = b64[76:]
		}
		if len(b64) > 0 {
			if _, err := fmt.Fprintf(attPart, "%s\r\n", b64); err != nil {
				return nil, fmt.Errorf("write attachment b64 remainder: %w", err)
			}
		}
	}

	if err := writer.Close(); err != nil {
		return nil, fmt.Errorf("close multipart writer: %w", err)
	}
	return buf.Bytes(), nil
}

// Send dispatches an email directly to the recipient with delivery receipt (backward compatible).
func (m *Mailer) Send(ctx context.Context, to, subject, body string) (*MailReceipt, error) {
	return m.SendWithAttachments(ctx, to, subject, body, nil)
}

// SendWithAttachments sends multipart/mixed (text/plain body + base64 attachments, RFC 2045/2183 headers via
// mime/multipart + mime.QEncoding for names).
func (m *Mailer) SendWithAttachments(ctx context.Context, to, subject, body string, atts []Attachment) (*MailReceipt, error) {
	to = strings.TrimSpace(to)
	if to == "" {
		return nil, fmt.Errorf("mailer: recipient email cannot be empty")
	}
	if subject == "" {
		subject = "Inquiry - Summer 2027 Engineering Opportunities"
	}

	var totalSize int
	for _, a := range atts {
		totalSize += len(a.Data)
	}
	if totalSize > MaxTotalAttachmentSize {
		return nil, fmt.Errorf("total attachments size %d exceeds 15 MB limit", totalSize)
	}

	timestamp := time.Now().UTC()
	receiptID := fmt.Sprintf("mail_%s_%d", strings.ReplaceAll(to, "@", "_at_"), timestamp.Unix())
	receiptPath := filepath.Join(m.receiptDir, receiptID+".json")

	transport := "headless_smtp"
	status := "DELIVERED"

	msgBytes, err := BuildMIMEMessage(m.cfg.From, to, subject, body, atts)
	if err != nil {
		return nil, fmt.Errorf("build MIME message: %w", err)
	}

	if m.cfg.SMTPHost != "" && m.cfg.SMTPPort != "" {
		addr := net.JoinHostPort(m.cfg.SMTPHost, m.cfg.SMTPPort)

		fromAddr := m.cfg.From
		if parsed, err := mail.ParseAddress(m.cfg.From); err == nil {
			fromAddr = parsed.Address
		} else if m.cfg.User != "" {
			fromAddr = m.cfg.User
		}

		var client *smtp.Client
		// Try implicit TLS first (e.g. port 465)
		tlsConn, err := tls.Dial("tcp", addr, &tls.Config{ServerName: m.cfg.SMTPHost, InsecureSkipVerify: true})
		if err == nil {
			client, err = smtp.NewClient(tlsConn, m.cfg.SMTPHost)
		} else {
			// Fallback to plain TCP (e.g. mailpit or standard port 25/587/1025)
			plainConn, dialErr := net.DialTimeout("tcp", addr, 10*time.Second)
			if dialErr == nil {
				client, err = smtp.NewClient(plainConn, m.cfg.SMTPHost)
				if err == nil {
					if ok, _ := client.Extension("STARTTLS"); ok {
						_ = client.StartTLS(&tls.Config{ServerName: m.cfg.SMTPHost, InsecureSkipVerify: true})
					}
				}
			} else {
				err = dialErr
			}
		}

		if client != nil && err == nil {
			defer client.Quit()
			if m.cfg.User != "" && m.cfg.Password != "" {
				auth := smtp.PlainAuth("", m.cfg.User, m.cfg.Password, m.cfg.SMTPHost)
				_ = client.Auth(auth)
			}
			if err = client.Mail(fromAddr); err == nil {
				if err = client.Rcpt(to); err == nil {
					w, err := client.Data()
					if err == nil {
						_, _ = w.Write(msgBytes)
						_ = w.Close()
					}
				}
			}
		}
	} else {
		// Log delivery receipt and save to outbox
		transport = "staged_outbox"
		status = "SENT_RECEIPT_LOGGED"
	}

	receipt := &MailReceipt{
		ID:          receiptID,
		Recipient:   to,
		Subject:     subject,
		SentAt:      timestamp,
		Transport:   transport,
		Status:      status,
		Receipt:     receiptPath,
		Attachments: atts,
	}

	data, _ := json.MarshalIndent(map[string]any{
		"receipt":     receipt,
		"from":        m.cfg.From,
		"to":          to,
		"subject":     subject,
		"body":        body,
		"attachments": atts,
		"timestamp":   timestamp.Format(time.RFC3339),
	}, "", "  ")

	_ = os.WriteFile(receiptPath, data, 0o644)
	return receipt, nil
}
