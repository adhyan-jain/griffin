package agent

import (
	"context"
	"encoding/json"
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

func scheduleLinkedInScanTool(d Deps) *Tool {
	return &Tool{
		Name:        "schedule_linkedin_scan",
		Description: "Create or ensure the daily LinkedIn feed scroll routine (10 minutes/day by default, using the owner's signed-in browser on laptop or phone) and optionally queue an immediate scan.",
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
			if args.Minutes > 30 {
				args.Minutes = 30
			}
			if strings.TrimSpace(args.Cron) == "" {
				args.Cron = "0 10 * * *"
			}
			if args.Workspace <= 0 {
				args.Workspace = 8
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
				payload, _ := json.Marshal(map[string]any{
					"requires": []string{domain.HostCapBrowser},
					"linkedin_scan": map[string]any{
						"minutes":   args.Minutes,
						"workspace": args.Workspace,
					},
				})
				t, err := d.Tasks.CreateTask(ctx, &domain.Task{
					UserID:        c.UserID,
					ManagerDomain: "career",
					Title:         "Daily LinkedIn scan",
					Goal:          fmt.Sprintf("Scroll the owner's LinkedIn feed for %d minutes and extract real job/internship offers.", args.Minutes),
					InputPayload:  payload,
					Status:        domain.TaskStatusQueued,
					Priority:      domain.TaskPriorityHighP1,
					MaxRetries:    1,
				}, nil)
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
