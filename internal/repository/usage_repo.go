package repository

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/griffin/core/internal/database"
	"github.com/griffin/core/internal/domain"
)

// UsageRepository persists and aggregates task_usage telemetry rows (ADR-145).
type UsageRepository interface {
	Record(ctx context.Context, u *domain.TaskUsage) error
	Summarize(ctx context.Context, userID uuid.UUID, days int) (*domain.UsageReport, error)
}

// PostgresUsageRepository implements UsageRepository against PostgreSQL.
type PostgresUsageRepository struct {
	pool database.Querier
}

// NewPostgresUsageRepository creates a PostgresUsageRepository.
func NewPostgresUsageRepository(pool database.Querier) *PostgresUsageRepository {
	return &PostgresUsageRepository{pool: pool}
}

// Record inserts a single task_usage telemetry row.
func (r *PostgresUsageRepository) Record(ctx context.Context, u *domain.TaskUsage) error {
	if u == nil {
		return nil
	}
	if u.ID == uuid.Nil {
		u.ID = uuid.New()
	}
	if u.CreatedAt.IsZero() {
		u.CreatedAt = time.Now().UTC()
	}
	_, err := r.pool.Exec(ctx, `
		INSERT INTO task_usage (
			id, user_id, task_id, engine, model,
			input_tokens, output_tokens, duration_ms,
			vram_peak_mb, energy_j, flops_est, cost_usd, created_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)`,
		u.ID, u.UserID, u.TaskID, u.Engine, u.Model,
		u.InputTokens, u.OutputTokens, u.DurationMS,
		u.VRAMPeakMB, u.EnergyJ, u.FLOPsEst, u.CostUSD, u.CreatedAt,
	)
	if err != nil {
		return fmt.Errorf("record task usage: %w", err)
	}
	return nil
}

// Summarize aggregates usage by engine over the trailing N days (default 1, max 90).
func (r *PostgresUsageRepository) Summarize(ctx context.Context, userID uuid.UUID, days int) (*domain.UsageReport, error) {
	if days <= 0 {
		days = 1
	}
	if days > 90 {
		days = 90
	}
	since := time.Now().UTC().Add(-time.Duration(days) * 24 * time.Hour)

	rows, err := r.pool.Query(ctx, `
		SELECT
			engine,
			COUNT(*)::int AS turns,
			COALESCE(SUM(input_tokens), 0)::bigint AS input_tokens,
			COALESCE(SUM(output_tokens), 0)::bigint AS output_tokens,
			COALESCE(SUM(duration_ms), 0)::bigint AS duration_ms,
			MAX(vram_peak_mb) AS vram_peak_mb,
			SUM(energy_j) AS energy_j,
			SUM(flops_est) AS flops_est,
			COALESCE(SUM(cost_usd), 0)::double precision AS cost_usd
		FROM task_usage
		WHERE user_id = $1 AND created_at >= $2
		GROUP BY engine
		ORDER BY turns DESC, engine ASC`, userID, since)
	if err != nil {
		return nil, fmt.Errorf("summarize task usage: %w", err)
	}
	defer rows.Close()

	report := &domain.UsageReport{
		Days:     days,
		ByEngine: []domain.EngineUsage{},
		Totals:   domain.EngineUsage{Engine: "total"},
	}

	var totalEnergy float64
	var hasEnergy bool
	var totalFlops float64
	var hasFlops bool

	for rows.Next() {
		var eu domain.EngineUsage
		if err := rows.Scan(
			&eu.Engine, &eu.Turns, &eu.InputTokens, &eu.OutputTokens,
			&eu.DurationMS, &eu.VRAMPeakMB, &eu.EnergyJ, &eu.FLOPsEst, &eu.CostUSD,
		); err != nil {
			return nil, err
		}
		report.ByEngine = append(report.ByEngine, eu)
		report.Totals.Turns += eu.Turns
		report.Totals.InputTokens += eu.InputTokens
		report.Totals.OutputTokens += eu.OutputTokens
		report.Totals.DurationMS += eu.DurationMS
		report.Totals.CostUSD += eu.CostUSD
		if eu.VRAMPeakMB != nil && (report.Totals.VRAMPeakMB == nil || *eu.VRAMPeakMB > *report.Totals.VRAMPeakMB) {
			v := *eu.VRAMPeakMB
			report.Totals.VRAMPeakMB = &v
		}
		if eu.EnergyJ != nil {
			totalEnergy += *eu.EnergyJ
			hasEnergy = true
		}
		if eu.FLOPsEst != nil {
			totalFlops += *eu.FLOPsEst
			hasFlops = true
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if hasEnergy {
		report.Totals.EnergyJ = &totalEnergy
	}
	if hasFlops {
		report.Totals.FLOPsEst = &totalFlops
	}
	return report, nil
}
