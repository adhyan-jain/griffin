package repository

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/griffin/core/internal/database"
	"github.com/griffin/core/internal/domain"
	"github.com/griffin/core/internal/policy"
)

// PostgresPermissionMemoryRepository implements policy.MemoryStore using PostgreSQL.
type PostgresPermissionMemoryRepository struct {
	pool database.Querier
}

// NewPostgresPermissionMemoryRepository builds a new PostgresPermissionMemoryRepository.
func NewPostgresPermissionMemoryRepository(pool database.Querier) *PostgresPermissionMemoryRepository {
	return &PostgresPermissionMemoryRepository{pool: pool}
}

func (r *PostgresPermissionMemoryRepository) Record(ctx context.Context, userID uuid.UUID, key string, class policy.Class, d policy.DecisionType, at time.Time) (policy.MemoryRow, error) {
	var query string
	switch d {
	case policy.DecisionApproved:
		query = `
			INSERT INTO permission_memory (
				user_id, permission_key, action_class, times_approved, times_denied, times_edited,
				consecutive_unedited_approvals, last_denied_at, last_decision_at, suggestion_state, last_updated
			) VALUES (
				$1, $2, $3, 1, 0, 0,
				1, NULL, $4, 'none', NOW()
			)
			ON CONFLICT (user_id, permission_key) DO UPDATE SET
				times_approved = permission_memory.times_approved + 1,
				consecutive_unedited_approvals = permission_memory.consecutive_unedited_approvals + 1,
				last_decision_at = $4,
				last_updated = NOW()
			RETURNING user_id, permission_key, action_class, times_approved, times_denied, times_edited,
			          consecutive_unedited_approvals, last_denied_at, last_decision_at, suggestion_state,
			          suggested_at, dismissed_until, accepted_rule, notes`
	case policy.DecisionApprovedEdited:
		query = `
			INSERT INTO permission_memory (
				user_id, permission_key, action_class, times_approved, times_denied, times_edited,
				consecutive_unedited_approvals, last_denied_at, last_decision_at, suggestion_state, last_updated
			) VALUES (
				$1, $2, $3, 1, 0, 1,
				0, NULL, $4, 'none', NOW()
			)
			ON CONFLICT (user_id, permission_key) DO UPDATE SET
				times_approved = permission_memory.times_approved + 1,
				times_edited = permission_memory.times_edited + 1,
				consecutive_unedited_approvals = 0,
				last_decision_at = $4,
				last_updated = NOW()
			RETURNING user_id, permission_key, action_class, times_approved, times_denied, times_edited,
			          consecutive_unedited_approvals, last_denied_at, last_decision_at, suggestion_state,
			          suggested_at, dismissed_until, accepted_rule, notes`
	case policy.DecisionDenied:
		query = `
			INSERT INTO permission_memory (
				user_id, permission_key, action_class, times_approved, times_denied, times_edited,
				consecutive_unedited_approvals, last_denied_at, last_decision_at, suggestion_state, last_updated
			) VALUES (
				$1, $2, $3, 0, 1, 0,
				0, $4, $4, 'none', NOW()
			)
			ON CONFLICT (user_id, permission_key) DO UPDATE SET
				times_denied = permission_memory.times_denied + 1,
				consecutive_unedited_approvals = 0,
				last_denied_at = $4,
				last_decision_at = $4,
				last_updated = NOW()
			RETURNING user_id, permission_key, action_class, times_approved, times_denied, times_edited,
			          consecutive_unedited_approvals, last_denied_at, last_decision_at, suggestion_state,
			          suggested_at, dismissed_until, accepted_rule, notes`
	default:
		return policy.MemoryRow{}, fmt.Errorf("unknown decision type %q", d)
	}

	var row policy.MemoryRow
	var classStr string
	var acceptedRuleJSON []byte

	err := r.pool.QueryRow(ctx, query, userID, key, string(class), at).Scan(
		&row.UserID,
		&row.Key,
		&classStr,
		&row.TimesApproved,
		&row.TimesDenied,
		&row.TimesEdited,
		&row.ConsecutiveUnedited,
		&row.LastDeniedAt,
		&row.LastDecisionAt,
		&row.SuggestionState,
		&row.SuggestedAt,
		&row.DismissedUntil,
		&acceptedRuleJSON,
		&row.Notes,
	)
	if err != nil {
		return policy.MemoryRow{}, fmt.Errorf("record permission decision: %w", err)
	}

	row.Class = policy.Class(classStr)
	if len(acceptedRuleJSON) > 0 {
		var rule policy.Rule
		if err := json.Unmarshal(acceptedRuleJSON, &rule); err == nil {
			row.AcceptedRule = &rule
		}
	}
	return row, nil
}

func (r *PostgresPermissionMemoryRepository) ListSuggested(ctx context.Context, userID uuid.UUID) ([]policy.MemoryRow, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT user_id, permission_key, action_class, times_approved, times_denied, times_edited,
		       consecutive_unedited_approvals, last_denied_at, last_decision_at, suggestion_state,
		       suggested_at, dismissed_until, accepted_rule, notes
		FROM permission_memory
		WHERE user_id = $1 AND suggestion_state = 'suggested'
		ORDER BY suggested_at DESC NULLS LAST`, userID)
	if err != nil {
		return nil, fmt.Errorf("list suggested permissions: %w", err)
	}
	defer rows.Close()

	var result []policy.MemoryRow
	for rows.Next() {
		var row policy.MemoryRow
		var classStr string
		var acceptedRuleJSON []byte
		if err := rows.Scan(
			&row.UserID,
			&row.Key,
			&classStr,
			&row.TimesApproved,
			&row.TimesDenied,
			&row.TimesEdited,
			&row.ConsecutiveUnedited,
			&row.LastDeniedAt,
			&row.LastDecisionAt,
			&row.SuggestionState,
			&row.SuggestedAt,
			&row.DismissedUntil,
			&acceptedRuleJSON,
			&row.Notes,
		); err != nil {
			return nil, fmt.Errorf("scan suggested permission: %w", err)
		}
		row.Class = policy.Class(classStr)
		if len(acceptedRuleJSON) > 0 {
			var rule policy.Rule
			if err := json.Unmarshal(acceptedRuleJSON, &rule); err == nil {
				row.AcceptedRule = &rule
			}
		}
		result = append(result, row)
	}
	return result, rows.Err()
}

func (r *PostgresPermissionMemoryRepository) Get(ctx context.Context, userID uuid.UUID, key string) (policy.MemoryRow, error) {
	var row policy.MemoryRow
	var classStr string
	var acceptedRuleJSON []byte

	err := r.pool.QueryRow(ctx, `
		SELECT user_id, permission_key, action_class, times_approved, times_denied, times_edited,
		       consecutive_unedited_approvals, last_denied_at, last_decision_at, suggestion_state,
		       suggested_at, dismissed_until, accepted_rule, notes
		FROM permission_memory
		WHERE user_id = $1 AND permission_key = $2`, userID, key).Scan(
		&row.UserID,
		&row.Key,
		&classStr,
		&row.TimesApproved,
		&row.TimesDenied,
		&row.TimesEdited,
		&row.ConsecutiveUnedited,
		&row.LastDeniedAt,
		&row.LastDecisionAt,
		&row.SuggestionState,
		&row.SuggestedAt,
		&row.DismissedUntil,
		&acceptedRuleJSON,
		&row.Notes,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return policy.MemoryRow{}, domain.ErrNotFound
	}
	if err != nil {
		return policy.MemoryRow{}, fmt.Errorf("get permission memory: %w", err)
	}

	row.Class = policy.Class(classStr)
	if len(acceptedRuleJSON) > 0 {
		var rule policy.Rule
		if err := json.Unmarshal(acceptedRuleJSON, &rule); err == nil {
			row.AcceptedRule = &rule
		}
	}
	return row, nil
}

func (r *PostgresPermissionMemoryRepository) SetState(ctx context.Context, userID uuid.UUID, key, state string, rule *policy.Rule, until *time.Time) error {
	var ruleJSON []byte
	if rule != nil {
		var err error
		ruleJSON, err = json.Marshal(rule)
		if err != nil {
			return fmt.Errorf("marshal accepted rule: %w", err)
		}
	}

	tag, err := r.pool.Exec(ctx, `
		UPDATE permission_memory SET
			suggestion_state = $3,
			accepted_rule = $4,
			dismissed_until = $5,
			suggested_at = CASE WHEN $3 = 'suggested' AND suggested_at IS NULL THEN NOW() ELSE suggested_at END,
			last_updated = NOW()
		WHERE user_id = $1 AND permission_key = $2`, userID, key, state, ruleJSON, until)
	if err != nil {
		return fmt.Errorf("update permission memory state: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrNotFound
	}
	return nil
}
