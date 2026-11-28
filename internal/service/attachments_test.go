package service

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"github.com/griffin/core/internal/domain"
)

type fakeArtifactRepo struct {
	art *domain.Artifact
	err error
}

func (f *fakeArtifactRepo) CreateArtifact(ctx context.Context, artifact *domain.Artifact) (*domain.Artifact, error) {
	return nil, nil
}
func (f *fakeArtifactRepo) GetArtifactByID(ctx context.Context, id uuid.UUID) (*domain.Artifact, error) {
	return f.art, f.err
}
func (f *fakeArtifactRepo) GetArtifactByIDAndUser(ctx context.Context, id uuid.UUID, userID uuid.UUID) (*domain.Artifact, error) {
	return f.art, f.err
}
func (f *fakeArtifactRepo) GetArtifactByObjectKey(ctx context.Context, bucket, objectKey string) (*domain.Artifact, error) {
	return f.art, f.err
}
func (f *fakeArtifactRepo) ListArtifacts(ctx context.Context, userID uuid.UUID, taskID *uuid.UUID) ([]*domain.Artifact, error) {
	return nil, nil
}
func (f *fakeArtifactRepo) DeleteArtifact(ctx context.Context, id uuid.UUID, userID uuid.UUID) error {
	return nil
}
func (f *fakeArtifactRepo) UpdateArtifactContentInfo(ctx context.Context, id uuid.UUID, userID uuid.UUID, size int64, checksum string) (*domain.Artifact, error) {
	return nil, nil
}

func TestAttachmentResolver_ResumeFocus(t *testing.T) {
	tmpDir := t.TempDir()
	resumeBackend := filepath.Join(tmpDir, "Resume_Backend.pdf")
	_ = os.WriteFile(resumeBackend, []byte("%PDF-1.4 backend resume"), 0o644)
	resumeAI := filepath.Join(tmpDir, "Resume_AI_ML.pdf")
	_ = os.WriteFile(resumeAI, []byte("%PDF-1.4 ai/ml resume"), 0o644)
	resumeSDE := filepath.Join(tmpDir, "Resume_SDE.pdf")
	_ = os.WriteFile(resumeSDE, []byte("%PDF-1.4 sde resume"), 0o644)

	resolver := &AttachmentResolver{
		ResumeFiles: map[string]string{
			"backend":              resumeBackend,
			"AI/ML":                resumeAI,
			"software engineering": resumeSDE,
		},
	}

	ctx := context.Background()
	user := uuid.New()

	// Backend
	att, err := resolver.Resolve(ctx, user, AttachmentRef{Kind: "resume", Focus: "backend"})
	if err != nil {
		t.Fatalf("Resolve backend failed: %v", err)
	}
	if att.Name != "Resume_Backend.pdf" {
		t.Errorf("att.Name = %q, want Resume_Backend.pdf", att.Name)
	}
	if att.ContentType != "application/pdf" {
		t.Errorf("ContentType = %q, want application/pdf", att.ContentType)
	}

	// AI/ML
	attAI, err := resolver.Resolve(ctx, user, AttachmentRef{Kind: "resume", Focus: "AI/ML"})
	if err != nil {
		t.Fatalf("Resolve AI/ML failed: %v", err)
	}
	if attAI.Name != "Resume_AI_ML.pdf" {
		t.Errorf("attAI.Name = %q, want Resume_AI_ML.pdf", attAI.Name)
	}

	// Unknown focus
	if _, err := resolver.Resolve(ctx, user, AttachmentRef{Kind: "resume", Focus: "gardening"}); err == nil {
		t.Errorf("expected error for unknown resume focus")
	}

	// Disallow raw file paths or invalid kinds
	if _, err := resolver.Resolve(ctx, user, AttachmentRef{Kind: "raw_path", Focus: "/etc/passwd"}); err == nil {
		t.Errorf("expected error for invalid kind")
	}
}

func TestAttachmentResolver_Artifact(t *testing.T) {
	tmpDir := t.TempDir()
	artFile := filepath.Join(tmpDir, "Project_Spec.pdf")
	_ = os.WriteFile(artFile, []byte("%PDF-1.4 project spec"), 0o644)

	artID := uuid.New()
	userID := uuid.New()
	title := "Project_Spec.pdf"
	mime := "application/pdf"

	fakeRepo := &fakeArtifactRepo{
		art: &domain.Artifact{
			ID:         artID,
			UserID:     userID,
			Title:      title,
			StorageURI: "file://" + artFile,
			MimeType:   &mime,
		},
	}

	resolver := NewAttachmentResolver(fakeRepo, nil)
	att, err := resolver.Resolve(context.Background(), userID, AttachmentRef{Kind: "artifact", ID: artID})
	if err != nil {
		t.Fatalf("Resolve artifact failed: %v", err)
	}
	if att.Name != title {
		t.Errorf("att.Name = %q, want %q", att.Name, title)
	}
}
