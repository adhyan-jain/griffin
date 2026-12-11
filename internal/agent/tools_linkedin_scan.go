package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/griffin/core/internal/domain"
)

// ScheduleCreator creates a new recurring routine (repository.ScheduleRepository satisfies it).
type ScheduleCreator interface {
	CreateSchedule(ctx context.Context, s *domain.Schedule) (*domain.Schedule, error)
}

type LinkedInTaskCreator interface {
	CreateTask(ctx context.Context, task *domain.Task, dependencyIDs []uuid.UUID) (*domain.Task, error)
}

func scheduleLinkedInScanTool(d Deps) *Tool {
	return &Tool{
		Name:        "schedule_linkedin_scan",
		Description: "Create or update the recurring daily LinkedIn feed scan. Use scan_linkedin_feed when the owner asks to scroll LinkedIn now; run_now is available when the owner explicitly wants both.",
		Effect:      EffectInternal,
		Schema: obj(map[string]any{
			"minutes":   num("how many minutes to scroll LinkedIn each day (default 10)"),
			"cron":      str("5-field IST cron expression (default '0 10 * * *' for 10:00 AM IST daily)"),
			"workspace": num("Hyprland workspace number for Chrome on laptop (default 8)"),
			"run_now":   flag("also queue an immediate LinkedIn feed scan right now"),
		}),
		Run: func(ctx context.Context, c *Call, raw json.RawMessage) (Output, error) {
			var args struct {
				Minutes   int    `json:"minutes"`
				Cron      string `json:"cron"`
				Workspace int    `json:"workspace"`
				RunNow    bool   `json:"run_now"`
			}
			_ = decode(raw, &args)
			if args.Minutes <= 0 {
				args.Minutes = 10
			}
			if args.Minutes > 180 {
				args.Minutes = 180
			}
			if strings.TrimSpace(args.Cron) == "" {
				args.Cron = "0 10 * * *"
			}
			if args.Workspace <= 0 {
				args.Workspace = 8
			} else if args.Workspace > 10 {
				args.Workspace = 10
			}

			tpl, _ := json.Marshal(map[string]any{
				"title": "Daily LinkedIn scan",
				"goal":  fmt.Sprintf("Scroll the owner's LinkedIn feed for %d minutes and extract real job/internship offers.", args.Minutes),
				"requires": []string{
					domain.HostCapBrowser,
				},
				"linkedin_scan": map[string]any{
					"minutes":   args.Minutes,
					"workspace": args.Workspace,
				},
			})

			var parts []string
			if d.Routines != nil {
				existing, err := d.Routines.ListSchedules(ctx, c.UserID)
				if err == nil {
					var found *domain.Schedule
					for _, s := range existing {
						if strings.EqualFold(s.Name, "Daily LinkedIn scan") {
							found = s
							break
						}
					}
					if found != nil {
						found.CronExpression = args.Cron
						found.Timezone = "Asia/Kolkata"
						found.TaskSpecTemplate = tpl
						found.IsPaused = false
						if err := d.Routines.UpdateSchedule(ctx, found); err != nil {
							return Output{}, err
						}
						parts = append(parts, fmt.Sprintf("Updated 'Daily LinkedIn scan' (%s IST, %d min).", args.Cron, args.Minutes))
					} else if creator, ok := d.Routines.(ScheduleCreator); ok {
						if _, err := creator.CreateSchedule(ctx, &domain.Schedule{
							ID:               uuid.New(),
							UserID:           c.UserID,
							ManagerDomain:    "career",
							Name:             "Daily LinkedIn scan",
							CronExpression:   args.Cron,
							Timezone:         "Asia/Kolkata",
							TaskSpecTemplate: tpl,
							NextRunAt:        time.Now().UTC().Add(1 * time.Minute),
						}); err != nil {
							return Output{}, err
						}
						parts = append(parts, fmt.Sprintf("Scheduled 'Daily LinkedIn scan' (%s IST, %d min).", args.Cron, args.Minutes))
					}
				}
			}
			if args.RunNow && d.Tasks != nil {
				t, err := queueLinkedInScan(ctx, d.Tasks, c.UserID, args.Minutes, args.Workspace, "Daily LinkedIn scan", c.IdempotencyKey)
				if err != nil {
					return Output{}, err
				}
				parts = append(parts, fmt.Sprintf("Queued immediate LinkedIn scan task %s.", t.ID))
			}

			if len(parts) == 0 {
				return Output{Text: "LinkedIn scan scheduling is not configured."}, nil
			}
			return Output{Text: strings.Join(parts, " "), Wake: args.RunNow}, nil
		},
	}
}

func scanLinkedInFeedTool(d Deps) *Tool {
	return &Tool{
		Name:        "scan_linkedin_feed",
		Description: "Immediately scroll the owner's signed-in LinkedIn feed. With a configured classifier, report candidate internship offers in the task result; without one, report only the count of posts that could not be verified. This does not modify shared lists. Use for requests to scroll, check, or scan LinkedIn now. Never like, comment, follow, message, connect, or apply.",
		Effect:      EffectInternal,
		Schema: obj(map[string]any{
			"minutes":   num("how long to scroll (default 5 minutes; maximum 180)"),
			"workspace": num("Hyprland workspace for the laptop browser (default 8)"),
		}),
		Run: func(ctx context.Context, c *Call, raw json.RawMessage) (Output, error) {
			var args struct {
				Minutes   int `json:"minutes"`
				Workspace int `json:"workspace"`
			}
			_ = decode(raw, &args)
			if args.Minutes <= 0 {
				args.Minutes = 5
			}
			if args.Minutes > 180 {
				args.Minutes = 180
			}
			if args.Workspace <= 0 {
				args.Workspace = 8
			} else if args.Workspace > 10 {
				args.Workspace = 10
			}
			t, err := queueLinkedInScan(ctx, d.Tasks, c.UserID, args.Minutes, args.Workspace, "Scan LinkedIn feed", c.IdempotencyKey)
			if err != nil {
				return Output{}, err
			}
			return Output{Text: fmt.Sprintf("Queued read-only LinkedIn feed scan task %s for %d minutes. It will scroll the signed-in feed; candidate posts are returned only when verified by the configured classifier. The scan will report unverified counts and leave shared lists unchanged.", t.ID, args.Minutes), Wake: true}, nil
		},
	}
}

func queueLinkedInScan(ctx context.Context, tasks LinkedInTaskCreator, userID uuid.UUID, minutes, workspace int, title string, idempotencyKey *string) (*domain.Task, error) {
	payload, _ := json.Marshal(map[string]any{
		"requires":      []string{domain.HostCapBrowser},
		"linkedin_scan": map[string]any{"minutes": minutes, "workspace": workspace},
	})
	task, err := tasks.CreateTask(ctx, &domain.Task{
		UserID:         userID,
		ManagerDomain:  "career",
		Title:          title,
		Goal:           fmt.Sprintf("Scroll the owner's signed-in LinkedIn feed for %d minutes and report candidate internship offers in this task result. Label unverified posts. Do not modify shared lists or interact with posts.", minutes),
		InputPayload:   payload,
		Status:         domain.TaskStatusQueued,
		Priority:       domain.TaskPriorityHighP1,
		MaxRetries:     1,
		IdempotencyKey: idempotencyKey,
	}, nil)
	if err == nil || !errors.Is(err, domain.ErrIdempotentConflict) || idempotencyKey == nil {
		return task, err
	}
	if getter, ok := tasks.(interface {
		GetTaskByIdempotencyKey(context.Context, uuid.UUID, string) (*domain.Task, error)
	}); ok {
		return getter.GetTaskByIdempotencyKey(ctx, userID, *idempotencyKey)
	}
	return nil, err
}
