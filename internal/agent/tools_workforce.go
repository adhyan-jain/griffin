package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/griffin/core/internal/domain"
	"github.com/griffin/core/internal/repository"
)

func workforceBoard(d Deps) *Tool {
	return &Tool{
		Name:        "workforce_board",
		Description: "Return the owner's Workforce Kanban board grouped into queued, running, waiting, done_today, and failed tasks.",
		Effect:      EffectRead,
		Schema:      obj(map[string]any{}),
		Run: func(ctx context.Context, c *Call, _ json.RawMessage) (Output, error) {
			tasks, err := d.Tasks.ListTasks(ctx, repository.TaskFilter{
				UserID: &c.UserID,
				Limit:  200,
			})
			if err != nil {
				return Output{}, err
			}

			loc, err := time.LoadLocation("Asia/Kolkata")
			if err != nil || loc == nil {
				loc = time.FixedZone("IST", 5*3600+30*60)
			}
			nowIST := time.Now().In(loc)
			startOfToday := time.Date(nowIST.Year(), nowIST.Month(), nowIST.Day(), 0, 0, 0, 0, loc).UTC()

			var queued, running, waiting, doneToday, failed []string
			for _, t := range tasks {
				if t == nil {
					continue
				}
				label := fmt.Sprintf("- %s [%s] (%s)", t.Title, t.ManagerDomain, t.Status)
				switch t.Status {
				case domain.TaskStatusCreated, domain.TaskStatusRouted, domain.TaskStatusQueued:
					queued = append(queued, label)
				case domain.TaskStatusRunning, domain.TaskStatusVerifying, domain.TaskStatusRetrying:
					if t.LeasedBy != nil && *t.LeasedBy != "" {
						label += " on " + *t.LeasedBy
					}
					running = append(running, label)
				case domain.TaskStatusWaitingForDependency, domain.TaskStatusAwaitingApproval,
					domain.TaskStatusBlockedAwaitingProvider, domain.TaskStatusBlockedAwaitingInput:
					waiting = append(waiting, label)
				case domain.TaskStatusCompleted:
					if t.CompletedAt != nil && !t.CompletedAt.Before(startOfToday) {
						doneToday = append(doneToday, label)
					}
				case domain.TaskStatusFailed, domain.TaskStatusCancelled:
					if !t.UpdatedAt.Before(startOfToday) {
						failed = append(failed, label)
					}
				}
			}

			var sb strings.Builder
			writeCol := func(name string, items []string) {
				fmt.Fprintf(&sb, "%s (%d):\n", name, len(items))
				for _, item := range items {
					sb.WriteString(item + "\n")
				}
			}
			writeCol("Queued", queued)
			writeCol("Running", running)
			writeCol("Waiting", waiting)
			writeCol("Done today", doneToday)
			writeCol("Failed", failed)

			return Output{
				Text: strings.TrimSpace(sb.String()),
			}, nil
		},
	}
}
