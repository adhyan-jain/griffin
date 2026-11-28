package handlers

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/griffin/core/internal/api/httputil"
	"github.com/griffin/core/internal/api/middleware"
	"github.com/griffin/core/internal/domain"
	"github.com/griffin/core/internal/repository"
)

// ReportHandler serves the scorecard and a task's audit trail.
type ReportHandler struct {
	repo        *repository.ReportRepository
	qualityRepo repository.TaskQualityRepository
}

// NewReportHandler builds a ReportHandler.
func NewReportHandler(repo *repository.ReportRepository) *ReportHandler {
	return &ReportHandler{repo: repo}
}

// SetQualityRepo attaches a task quality repository to the report handler.
func (h *ReportHandler) SetQualityRepo(qr repository.TaskQualityRepository) {
	h.qualityRepo = qr
}

// Scorecard returns the counts and rates for the last ?days= (default 30, at most 365). With ?format=md it
// returns the table ready to paste into a README.
func (h *ReportHandler) Scorecard(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		httputil.ErrorJSON(w, err)
		return
	}
	days := 30
	if v := r.URL.Query().Get("days"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 365 {
			httputil.ErrorJSON(w, domain.ErrValidation)
			return
		}
		days = n
	}
	rows, err := h.repo.ScoreRows(r.Context(), userID, time.Now().AddDate(0, 0, -days))
	if err != nil {
		httputil.ErrorJSON(w, err)
		return
	}
	sc := domain.ComputeScorecard(rows)
	if r.URL.Query().Get("format") == "md" {
		w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
		_, _ = w.Write([]byte(domain.ScorecardMarkdown(sc, days)))
		return
	}
	httputil.JSON(w, http.StatusOK, sc)
}

// Audit returns the chained audit trail of one task and whether the chain verifies.
func (h *ReportHandler) Audit(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		httputil.ErrorJSON(w, err)
		return
	}
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		httputil.ErrorJSON(w, domain.ErrValidation)
		return
	}
	entries, err := h.repo.Audit(r.Context(), userID, id)
	if err != nil {
		httputil.ErrorJSON(w, err)
		return
	}
	httputil.JSON(w, http.StatusOK, map[string]any{
		"task_id": id, "entries": entries, "intact": domain.VerifyAudit(entries) == -1,
	})
}

// StreamScorecard streams task quality verdicts.
// GET /api/v1/scorecard/stream?after=<seq>&wait=<seconds>
// Returns: {"verdicts": TaskQuality[], "next": int64}
func (h *ReportHandler) StreamScorecard(w http.ResponseWriter, r *http.Request) {
	if h.qualityRepo == nil {
		httputil.ErrorJSON(w, domain.ErrNotFound)
		return
	}
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		httputil.ErrorJSON(w, err)
		return
	}

	var afterSeq int64 = 0
	if v := r.URL.Query().Get("after"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 0 {
			httputil.ErrorJSON(w, fmt.Errorf("%w: after must be a non-negative number", domain.ErrValidation))
			return
		}
		afterSeq = n
	}

	waitSec := 20
	if v := r.URL.Query().Get("wait"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			httputil.ErrorJSON(w, fmt.Errorf("%w: wait must be a non-negative number", domain.ErrValidation))
			return
		}
		if n > 20 {
			n = 20
		}
		waitSec = n
	}

	// 1. Immediate check
	rows, err := h.qualityRepo.ListAfter(r.Context(), userID, afterSeq, 50)
	if err != nil {
		httputil.ErrorJSON(w, err)
		return
	}
	if len(rows) > 0 {
		httputil.JSON(w, http.StatusOK, map[string]any{
			"verdicts": rows,
			"next":     rows[len(rows)-1].Seq,
		})
		return
	}

	if waitSec == 0 {
		httputil.JSON(w, http.StatusOK, map[string]any{
			"verdicts": []*domain.TaskQuality{},
			"next":     afterSeq,
		})
		return
	}

	// 2. Long-poll until waitSec deadline or request cancellation
	deadline := time.Now().Add(time.Duration(waitSec) * time.Second)
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
			rows, err := h.qualityRepo.ListAfter(r.Context(), userID, afterSeq, 50)
			if err != nil {
				httputil.ErrorJSON(w, err)
				return
			}
			if len(rows) > 0 {
				httputil.JSON(w, http.StatusOK, map[string]any{
					"verdicts": rows,
					"next":     rows[len(rows)-1].Seq,
				})
				return
			}
			if time.Now().After(deadline) {
				httputil.JSON(w, http.StatusOK, map[string]any{
					"verdicts": []*domain.TaskQuality{},
					"next":     afterSeq,
				})
				return
			}
		}
	}
}

// BriefBuilder builds the morning brief for an owner.
type BriefBuilder interface {
	Build(ctx context.Context, userID uuid.UUID) (domain.Brief, error)
}

// PhaseBriefBuilder builds a phase-specific brief (morning or evening).
type PhaseBriefBuilder interface {
	BuildPhase(ctx context.Context, userID uuid.UUID, phase domain.BriefPhase) (domain.Brief, error)
}

// Brief returns today's brief or debrief. ?phase=evening returns the evening debrief. ?format=text returns just the words.
func BriefHandler(b BriefBuilder) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		userID, err := middleware.GetUserID(r.Context())
		if err != nil {
			httputil.ErrorJSON(w, err)
			return
		}
		phase := domain.BriefPhaseMorning
		if r.URL.Query().Get("phase") == "evening" {
			phase = domain.BriefPhaseEvening
		}
		var br domain.Brief
		if pb, ok := b.(PhaseBriefBuilder); ok {
			br, err = pb.BuildPhase(r.Context(), userID, phase)
		} else {
			br, err = b.Build(r.Context(), userID)
		}
		if err != nil {
			httputil.ErrorJSON(w, err)
			return
		}
		if r.URL.Query().Get("format") == "text" {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			_, _ = w.Write([]byte(br.Text))
			return
		}
		httputil.JSON(w, http.StatusOK, br)
	}
}
