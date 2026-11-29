package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"github.com/griffin/core/internal/domain"
)

// UsageReader summarizes task_usage telemetry for the usage_report tool.
type UsageReader interface {
	Summarize(ctx context.Context, userID uuid.UUID, days int) (*domain.UsageReport, error)
}

func usageReportTool(d Deps) *Tool {
	return &Tool{
		Name:        "usage_report",
		Description: "Summarize Griffin's model and local-GPU usage by engine (turns, tokens, duration, VRAM, energy, estimated FLOPs, and cost) over the last N days.",
		Effect:      EffectRead,
		Schema: obj(map[string]any{
			"days": num("number of trailing days to aggregate (default 1)"),
		}),
		Run: func(ctx context.Context, c *Call, raw json.RawMessage) (Output, error) {
			var args struct {
				Days int `json:"days"`
			}
			_ = decode(raw, &args)
			if args.Days <= 0 {
				args.Days = 1
			}
			report, err := d.Usage.Summarize(ctx, c.UserID, args.Days)
			if err != nil {
				return Output{}, err
			}
			if len(report.ByEngine) == 0 {
				return Output{Text: fmt.Sprintf("No model usage recorded in the last %d day(s).", report.Days)}, nil
			}
			var sb strings.Builder
			fmt.Fprintf(&sb, "Usage over last %d day(s):\n", report.Days)
			for _, e := range report.ByEngine {
				fmt.Fprintf(&sb, "- %s: %d turns, %d in / %d out tokens, %dms, $%.4f\n",
					e.Engine, e.Turns, e.InputTokens, e.OutputTokens, e.DurationMS, e.CostUSD)
			}
			return Output{Text: strings.TrimSpace(sb.String())}, nil
		},
	}
}
