package repository

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/griffin/core/internal/domain"
)

// MorningSnapshot reads canonical records. Until connectors supply a verified
// coverage window, external sections can report known records but cannot certify emptiness.
func (r *ReportRepository) MorningSnapshot(ctx context.Context, owner uuid.UUID, local time.Time) (domain.MorningSnapshot, error) {
	day := local.Format("2006-01-02")
	queries := []struct {
		name, coverage, query string
		authoritative         bool
		knownPartial          bool
		args                  []any
	}{
		{"deadlines", "Recorded inbound deadlines in the next seven days. Calendar coverage is unknown.",
			`SELECT id::text,title,created_at,deadline_at FROM inbound_events
              WHERE user_id=$1 AND deadline_at >= $2 AND deadline_at < $3 ORDER BY deadline_at,id`, false, false, []any{owner, local, local.AddDate(0, 0, 7)}},
		{"assessments", "Pending assessment records. Mailbox sync coverage is unknown.",
			`SELECT id::text,concat_ws(' · ',company,nullif(role,''),platform),updated_at,deadline FROM assessments
              WHERE user_id=$1 AND status='pending' ORDER BY deadline NULLS LAST,id`, false, false, []any{owner}},
		{"replies", "Recorded outreach replies in the previous 24 hours. Mailbox sync coverage is unknown.",
			`SELECT id::text,coalesce(nullif(name,''),handle),replied_at,NULL::timestamptz FROM outreach_targets
              WHERE user_id=$1 AND replied_at > $2 AND replied_at <= $3 ORDER BY replied_at DESC,id`, false, false, []any{owner, local.Add(-24 * time.Hour), local}},
		{"approvals", "All pending, unexpired Griffin approvals.",
			`SELECT id::text,summary,updated_at,expires_at FROM approvals WHERE user_id=$1 AND status='PENDING'
              AND (expires_at IS NULL OR expires_at > $2) ORDER BY created_at,id`, true, false, []any{owner, local}},
		{"dsa", "Assignments for this local day. External solved status has no verified sync window.",
			`SELECT slug,title,solved_at,NULL::timestamptz FROM dsa_items
              WHERE user_id=$1 AND assigned_on=$2::date ORDER BY ord,slug`, false, false, []any{owner, day}},
		{"priorities", "Open critical/high priority tasks in Griffin. Personal priorities outside the task list are unknown.",
			`SELECT id::text,title,created_at,scheduled_for FROM tasks
              WHERE user_id=$1 AND status NOT IN ('COMPLETED','FAILED','CANCELLED')
                AND priority IN ('CRITICAL_P0','HIGH_P1') ORDER BY priority,scheduled_for NULLS LAST,created_at,id`, false, true, []any{owner}},
	}
	snapshot := domain.MorningSnapshot{AsOf: local, Outcome: "blocked"}
	anyAvailable, allCovered := false, true
	for _, q := range queries {
		section := domain.MorningSection{Name: q.name, State: "unavailable", Coverage: q.coverage, Items: []domain.MorningItem{}}
		if q.query != "" {
			rows, err := r.pool.Query(ctx, q.query, q.args...)
			if err != nil {
				section.UnavailableReason = "query_failed"
				snapshot.Sections = append(snapshot.Sections, section)
				allCovered = false
				continue
			}
			sectionRead := true
			for rows.Next() {
				var item domain.MorningItem
				if err := rows.Scan(&item.ID, &item.Text, &item.RecordedAt, &item.DueAt); err != nil {
					sectionRead = false
					break
				}
				section.Items = append(section.Items, item)
			}
			if rows.Err() != nil {
				sectionRead = false
			}
			rows.Close()
			if !sectionRead {
				section.Items = []domain.MorningItem{}
				section.UnavailableReason = "read_failed"
				snapshot.Sections = append(snapshot.Sections, section)
				allCovered = false
				continue
			}
			anyAvailable = true
			section.ObservedAt = &local
		}
		if q.authoritative {
			section.LastVerifiedAt = &local
			section.State = "confirmed_empty"
			if len(section.Items) > 0 {
				section.State = "verified"
			}
			section.UnavailableReason = ""
		} else if q.knownPartial {
			section.State = "partial"
			section.UnavailableReason = "coverage_incomplete"
			allCovered = false
		} else if len(section.Items) > 0 {
			section.State = "partial"
			section.UnavailableReason = "coverage_incomplete"
			allCovered = false
		} else {
			section.UnavailableReason = "coverage_unknown"
			allCovered = false
		}
		snapshot.Sections = append(snapshot.Sections, section)
	}
	if anyAvailable {
		snapshot.Outcome = "partial"
	}
	if anyAvailable && allCovered {
		snapshot.Outcome = "verified"
	}
	return snapshot, nil
}
