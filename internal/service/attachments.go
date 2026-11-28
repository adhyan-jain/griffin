package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/uuid"

	"github.com/griffin/core/internal/domain"
	"github.com/griffin/core/internal/mailer"
	"github.com/griffin/core/internal/repository"
)

// AttachmentRef specifies an attachment by reference only. Re-exported from domain.
type AttachmentRef = domain.AttachmentRef

type StorageDownloader interface {
	Download(ctx context.Context, bucket, key string) ([]byte, error)
}

// AttachmentResolver loads attachments by reference only, enforcing owner scope and allowlists.
type AttachmentResolver struct {
	ArtifactRepo repository.ArtifactRepository
	Storage      StorageDownloader
	ResumeFiles  map[string]string // overrides domain.ResumeFiles in tests
}

func NewAttachmentResolver(repo repository.ArtifactRepository, storage StorageDownloader) *AttachmentResolver {
	return &AttachmentResolver{
		ArtifactRepo: repo,
		Storage:      storage,
		ResumeFiles:  domain.ResumeFiles,
	}
}

// Resolve validates and loads an AttachmentRef into a mailer.Attachment.
func (r *AttachmentResolver) Resolve(ctx context.Context, userID uuid.UUID, ref AttachmentRef) (mailer.Attachment, error) {
	kind := strings.ToLower(strings.TrimSpace(ref.Kind))
	switch kind {
	case "resume":
		resumes := r.ResumeFiles
		if resumes == nil {
			resumes = domain.ResumeFiles
		}
		var path string
		switch strings.ToLower(strings.TrimSpace(ref.Focus)) {
		case "backend", "sde-backend":
			path = resumes["backend"]
		case "ai", "ml", "ai/ml", "aiml", "ai/ml engineer":
			path = resumes["AI/ML"]
		case "sde", "software engineering", "swe", "general", "software engineer":
			path = resumes["software engineering"]
		default:
			// If an alum role title was passed in, map it via domain.RoleFocus
			rf := domain.RoleFocus(ref.Focus)
			if strings.Contains(strings.ToLower(ref.Focus), "backend") ||
				strings.Contains(strings.ToLower(ref.Focus), "ai") ||
				strings.Contains(strings.ToLower(ref.Focus), "ml") ||
				strings.Contains(strings.ToLower(ref.Focus), "software") ||
				strings.Contains(strings.ToLower(ref.Focus), "developer") ||
				strings.Contains(strings.ToLower(ref.Focus), "engineer") {
				path = resumes[rf]
			}
		}
		if path == "" {
			return mailer.Attachment{}, fmt.Errorf("unknown resume focus %q; expected backend, AI/ML, or software engineering", ref.Focus)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return mailer.Attachment{}, fmt.Errorf("read resume %s: %w", path, err)
		}
		name := filepath.Base(path)
		return mailer.NewAttachment(name, "application/pdf", data)

	case "artifact":
		if ref.ID == uuid.Nil {
			return mailer.Attachment{}, errors.New("artifact attachment requires a non-empty id")
		}
		if r == nil || r.ArtifactRepo == nil {
			return mailer.Attachment{}, errors.New("artifact repository not configured")
		}
		var art *domain.Artifact
		var err error
		if userID != uuid.Nil {
			art, err = r.ArtifactRepo.GetArtifactByIDAndUser(ctx, ref.ID, userID)
		} else {
			art, err = r.ArtifactRepo.GetArtifactByID(ctx, ref.ID)
		}
		if err != nil {
			return mailer.Attachment{}, fmt.Errorf("artifact %s not found: %w", ref.ID, err)
		}
		var data []byte
		if r.Storage != nil && art.Bucket != nil && art.ObjectKey != nil {
			data, err = r.Storage.Download(ctx, *art.Bucket, *art.ObjectKey)
			if err != nil {
				return mailer.Attachment{}, fmt.Errorf("download artifact %s: %w", ref.ID, err)
			}
		} else if art.StorageURI != "" && (strings.HasPrefix(art.StorageURI, "/") || strings.HasPrefix(art.StorageURI, "file://")) {
			localPath := strings.TrimPrefix(art.StorageURI, "file://")
			data, err = os.ReadFile(localPath)
			if err != nil {
				return mailer.Attachment{}, fmt.Errorf("read artifact file %s: %w", localPath, err)
			}
		} else {
			return mailer.Attachment{}, fmt.Errorf("artifact %s has no storage location or downloader", ref.ID)
		}

		name := art.Title
		if art.Filename != nil && *art.Filename != "" {
			name = *art.Filename
		}
		if name == "" {
			name = fmt.Sprintf("artifact_%s.pdf", art.ID.String()[:8])
		}
		contentType := "application/pdf"
		if art.MimeType != nil && *art.MimeType != "" {
			contentType = *art.MimeType
		}
		return mailer.NewAttachment(name, contentType, data)

	default:
		return mailer.Attachment{}, fmt.Errorf("unknown attachment kind %q (allowed: resume, artifact)", ref.Kind)
	}
}

// ResolveAll resolves multiple attachment references and validates total size limit.
func (r *AttachmentResolver) ResolveAll(ctx context.Context, userID uuid.UUID, refs []AttachmentRef) ([]mailer.Attachment, error) {
	if len(refs) == 0 {
		return nil, nil
	}
	atts := make([]mailer.Attachment, 0, len(refs))
	var totalSize int
	for _, ref := range refs {
		att, err := r.Resolve(ctx, userID, ref)
		if err != nil {
			return nil, err
		}
		totalSize += att.Size
		if totalSize > mailer.MaxTotalAttachmentSize {
			return nil, fmt.Errorf("total attachments size %d exceeds 15 MB limit", totalSize)
		}
		atts = append(atts, att)
	}
	return atts, nil
}
