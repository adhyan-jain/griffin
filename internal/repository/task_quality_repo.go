package repository

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/griffin/core/internal/database"
	"github.com/griffin/core/internal/domain"
)

// TaskQualityRepository manages persistence and streaming queries for task quality verdicts.
type TaskQualityRepository interface {
	Record(ctx context.Context, q *domain.TaskQuality) error
	ListAfter(ctx context.Context, userID uuid.UUID, afterSeq int64, limit int) ([]*domain.TaskQuality, error)
	Get(ctx context.Context, userID, taskID uuid.UUID) (*domain.TaskQuality, error)
	ListDegraded(ctx context.Context, userID uuid.UUID, limit int) ([]*domain.TaskQuality, error)
}

// PostgresTaskQualityRepository implements TaskQualityRepository against PostgreSQL.
type PostgresTaskQualityRepository struct {
	pool database.Querier
}

// NewPostgresTaskQualityRepository creates a new PostgresTaskQualityRepository.
func NewPostgresTaskQualityRepository(pool database.Querier) *PostgresTaskQualityRepository {
	return &PostgresTaskQualityRepository{pool: pool}
}

// Record persists a task's quality verdict.
func (r *PostgresTaskQualityRepository) Record(ctx context.Context, q *domain.TaskQuality) error {
	if q == nil {
		return errors.New("task quality cannot be nil")
	}
	if q.TaskID == uuid.Nil {
		return fmt.Errorf("%w: task_id is required", domain.ErrValidation)
	}
	if q.UserID == uuid.Nil {
		return fmt.Errorf("%w: user_id is required", domain.ErrValidation)
	}
	if q.Verdict != domain.QualityVerdictPassed && q.Verdict != domain.QualityVerdictDegraded {
		return fmt.Errorf("%w: invalid quality verdict %q", domain.ErrValidation, q.Verdict)
	}
	if q.Scorer == "" {
		q.Scorer = "system1"
	}
	reasonsJSON, err := json.Marshal(q.Reasons)
	if err != nil {
		return fmt.Errorf("marshal reasons: %w", err)
	}
	if q.Reasons == nil {
		reasonsJSON = []byte("[]")
	}

	query := `
		INSERT INTO task_quality (task_id, user_id, score, verdict, reasons, scorer)
		VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT (task_id) DO UPDATE SET
			user_id = EXCLUDED.user_id,
			score = EXCLUDED.score,
			verdict = EXCLUDED.verdict,
			reasons = EXCLUDED.reasons,
			scorer = EXCLUDED.scorer,
			created_at = NOW()
		RETURNING seq, created_at;`

	err = r.pool.QueryRow(ctx, query, q.TaskID, q.UserID, q.Score, q.Verdict, reasonsJSON, q.Scorer).
		Scan(&q.Seq, &q.CreatedAt)
	if err != nil {
		return fmt.Errorf("record task quality: %w", err)
	}
	return nil
}

// ListAfter retrieves quality records for an owner strictly after seq, ordered by seq ascending.
func (r *PostgresTaskQualityRepository) ListAfter(ctx context.Context, userID uuid.UUID, afterSeq int64, limit int) ([]*domain.TaskQuality, error) {
	if limit <= 0 || limit > 100 {
		limit = 50
	}

	query := `
		SELECT task_id, user_id, seq, score, verdict, reasons, scorer, created_at
		FROM task_quality
		WHERE user_id = $1 AND seq > $2
		ORDER BY seq ASC
		LIMIT $3;`

	rows, err := r.pool.Query(ctx, query, userID, afterSeq, limit)
	if err != nil {
		return nil, fmt.Errorf("list task quality after: %w", err)
	}
	defer rows.Close()

	out := make([]*domain.TaskQuality, 0)
	for rows.Next() {
		var (
			q       domain.TaskQuality
			reasons []byte
		)
		if err := rows.Scan(&q.TaskID, &q.UserID, &q.Seq, &q.Score, &q.Verdict, &reasons, &q.Scorer, &q.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan task quality: %w", err)
		}
		if len(reasons) > 0 {
			_ = json.Unmarshal(reasons, &q.Reasons)
		}
		if q.Reasons == nil {
			q.Reasons = []string{}
		}
		out = append(out, &q)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("rows task quality: %w", err)
	}
	return out, nil
}

// Get retrieves a task quality record by task ID for an owner.
func (r *PostgresTaskQualityRepository) Get(ctx context.Context, userID, taskID uuid.UUID) (*domain.TaskQuality, error) {
	query := `
		SELECT task_id, user_id, seq, score, verdict, reasons, scorer, created_at
		FROM task_quality
		WHERE user_id = $1 AND task_id = $2;`

	var (
		q       domain.TaskQuality
		reasons []byte
	)
	err := r.pool.QueryRow(ctx, query, userID, taskID).
		Scan(&q.TaskID, &q.UserID, &q.Seq, &q.Score, &q.Verdict, &reasons, &q.Scorer, &q.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, domain.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get task quality: %w", err)
	}
	if len(reasons) > 0 {
		_ = json.Unmarshal(reasons, &q.Reasons)
	}
	if q.Reasons == nil {
		q.Reasons = []string{}
	}
	return &q, nil
}

// GetForTasks retrieves the newest quality verdict for each requested task in one query.
func (r *PostgresTaskQualityRepository) GetForTasks(ctx context.Context, userID uuid.UUID, taskIDs []uuid.UUID) (map[uuid.UUID]*domain.TaskQuality, error) {
	out := make(map[uuid.UUID]*domain.TaskQuality, len(taskIDs))
	if len(taskIDs) == 0 {
		return out, nil
	}
	rows, err := r.pool.Query(ctx, `SELECT DISTINCT ON (task_id) task_id,user_id,seq,score,verdict,reasons,scorer,created_at
		FROM task_quality WHERE user_id=$1 AND task_id=ANY($2::uuid[]) ORDER BY task_id,seq DESC`, userID, taskIDs)
	if err != nil {
		return nil, fmt.Errorf("get task qualities: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var q domain.TaskQuality
		var reasons []byte
		if err := rows.Scan(&q.TaskID, &q.UserID, &q.Seq, &q.Score, &q.Verdict, &reasons, &q.Scorer, &q.CreatedAt); err != nil {
			return nil, err
		}
		if len(reasons) > 0 {
			_ = json.Unmarshal(reasons, &q.Reasons)
		}
		if q.Reasons == nil {
			q.Reasons = []string{}
		}
		out[q.TaskID] = &q
	}
	return out, rows.Err()
}

// ListDegraded retrieves recent degraded quality records for an owner.
func (r *PostgresTaskQualityRepository) ListDegraded(ctx context.Context, userID uuid.UUID, limit int) ([]*domain.TaskQuality, error) {
	if limit <= 0 || limit > 100 {
		limit = 50
	}

	query := `
		SELECT task_id, user_id, seq, score, verdict, reasons, scorer, created_at
		FROM task_quality
		WHERE user_id = $1 AND verdict = 'DEGRADED_NEEDS_REVIEW'
		ORDER BY created_at DESC
		LIMIT $2;`

	rows, err := r.pool.Query(ctx, query, userID, limit)
	if err != nil {
		return nil, fmt.Errorf("list degraded task quality: %w", err)
	}
	defer rows.Close()

	out := make([]*domain.TaskQuality, 0)
	for rows.Next() {
		var (
			q       domain.TaskQuality
			reasons []byte
		)
		if err := rows.Scan(&q.TaskID, &q.UserID, &q.Seq, &q.Score, &q.Verdict, &reasons, &q.Scorer, &q.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan degraded task quality: %w", err)
		}
		if len(reasons) > 0 {
			_ = json.Unmarshal(reasons, &q.Reasons)
		}
		if q.Reasons == nil {
			q.Reasons = []string{}
		}
		out = append(out, &q)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("rows degraded task quality: %w", err)
	}
	return out, nil
}
