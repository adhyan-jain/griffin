// Package hands is what a host does for steps that need more than a text answer: it acts on the owner's
// own devices (WhatsApp now; other apps, the browser and files as they are added). Every outward action goes
// through the permission gateway first, and anything the owner has not approved stops and asks.
package hands

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/google/uuid"

	"github.com/griffin/core/internal/domain"
	"github.com/griffin/core/internal/gateway"
	"github.com/griffin/core/internal/hands/desktop"
	"github.com/griffin/core/internal/hands/shell"
	"github.com/griffin/core/internal/hands/whatsapp"
	"github.com/griffin/core/internal/hostknowledge"
	"github.com/griffin/core/internal/localllm"
	"github.com/griffin/core/internal/policy"
	"github.com/griffin/core/internal/system1"
	"github.com/griffin/core/internal/worker"
)

// Messenger performs a messaging action. whatsapp.Messenger is the real one.
type Messenger interface {
	Do(ctx context.Context, act *domain.MessagingAction) (*whatsapp.Result, error)
}

// Executor runs the steps a host can do. A step with no hands action goes to Agent, the host's text
// executor, so one host handles both kinds of work.
type Executor struct {
	// Agent runs steps that need no hands. It may be nil on a host that only has hands.
	Agent worker.TaskExecutor
	// Gate authorizes outward actions. It is required: without it nothing outward may run.
	Gate *gateway.Gateway
	// WhatsApp is nil when this host has no way to reach WhatsApp.
	WhatsApp Messenger
	// Web is nil when this host does not offer web search and page reading.
	Web *WebService
	// Desktop provides media playback and desktop application management.
	Desktop *desktop.Service
	// Shell runs commands, drives tmux terminals and opens apps on the owner's laptop; nil unless the host opted in.
	Shell *shell.Service
	// Browser uses the owner's logged-in browser for a goal; nil when this host has none set up.
	Browser *BrowserService
	// LinkedIn scans the owner's LinkedIn feed into the shared Internships list; nil when not set up.
	LinkedIn *LinkedInService
	// KnowledgeSearch queries the local SQLite FTS5 knowledge base on the laptop host.
	KnowledgeSearch func(ctx context.Context, query string, k int) ([]hostknowledge.Snippet, error)
	// LocalLLM runs bounded extract/format_json/spellcheck/summarize_short tasks on local Ollama.
	LocalLLM *localllm.Client
	Logger   *slog.Logger
}

// Name implements worker.TaskExecutor.
func (e *Executor) Name() string {
	if e.Agent != nil {
		return "hands+" + e.Agent.Name()
	}
	return "hands"
}

// IsHealthy implements worker.TaskExecutor: the hands are healthy when the agent (if any) is.
func (e *Executor) IsHealthy(ctx context.Context) (bool, error) {
	if e.Agent != nil {
		return e.Agent.IsHealthy(ctx)
	}
	return true, nil
}

func fail(err error, retryable bool) (*worker.ExecutionResult, error) {
	return &worker.ExecutionResult{ExecutionID: uuid.New(), ProviderName: "hands", Status: "FAILED", Error: err, Retryable: retryable}, nil
}

// Execute implements worker.TaskExecutor.
func (e *Executor) Execute(ctx context.Context, task *domain.Task) (*worker.ExecutionResult, error) {
	if sa, err := domain.ParseShellAction(task.InputPayload); err != nil {
		return fail(err, false)
	} else if sa != nil {
		return e.runShell(ctx, task, sa)
	}
	if da, err := domain.ParseDesktopAction(task.InputPayload); err != nil {
		return fail(err, false)
	} else if da != nil {
		return e.runDesktop(ctx, task, da)
	}
	if ba, err := domain.ParseBrowserAction(task.InputPayload); err != nil {
		return fail(err, false)
	} else if ba != nil {
		return e.runBrowser(ctx, task, ba)
	}
	if ls, err := domain.ParseLinkedInScan(task.InputPayload); err != nil {
		return fail(err, false)
	} else if ls != nil {
		return e.runLinkedIn(ctx, task, ls)
	}
	if lp, err := domain.ParseLinkedInPeople(task.InputPayload); err != nil {
		return fail(err, false)
	} else if lp != nil {
		return e.runLinkedInPeople(ctx, task, lp)
	}
	if wa, err := domain.ParseWebAction(task.InputPayload); err != nil {
		return fail(err, false)
	} else if wa != nil {
		return e.runWeb(ctx, task, wa)
	}
	if ks, err := domain.ParseKnowledgeSearch(task.InputPayload); err != nil {
		return fail(err, false)
	} else if ks != nil {
		return e.runKnowledgeSearch(ctx, ks)
	}
	if llmAct, err := domain.ParseLocalLLM(task.InputPayload); err != nil {
		return fail(err, false)
	} else if llmAct != nil {
		return e.runLocalLLM(ctx, llmAct)
	}
	act, derived, err := e.messagingAction(ctx, task)
	if err != nil {
		return fail(err, false)
	}
	if act == nil {
		if e.Agent == nil {
			return fail(errors.New("this host does not run plain text steps"), false)
		}
		return e.Agent.Execute(ctx, task)
	}
	return e.runMessaging(ctx, task, act, derived)
}

// messagingAction returns the step's action. derived is true when it was written by an earlier agent
// step rather than declared in the step's own payload.
func (e *Executor) messagingAction(ctx context.Context, task *domain.Task) (*domain.MessagingAction, bool, error) {
	act, err := domain.ParseMessagingAction(task.InputPayload)
	if err != nil {
		return nil, false, err
	}
	if act != nil {
		return act, false, nil
	}
	if !requiresMessaging(task.InputPayload) {
		return nil, false, nil
	}
	act, err = ActionFromDependencies(worker.DependencyContextFrom(ctx))
	if err != nil {
		return nil, false, err
	}
	if act == nil {
		return nil, false, errors.New("this step needs a messaging action but the earlier step did not produce a usable one")
	}
	return act, true, nil
}

func requiresMessaging(payload json.RawMessage) bool {
	var v struct {
		Requires []string `json:"requires"`
	}
	if json.Unmarshal(payload, &v) != nil {
		return false
	}
	for _, r := range v.Requires {
		if strings.EqualFold(r, domain.HostCapMessaging) {
			return true
		}
	}
	return false
}

// intentContact is who the owner's own request named, when the plan recorded it. An action an agent
// composed may go to this contact without a fresh ask (if the policy says auto); to anyone else it asks.
func intentContact(payload json.RawMessage) string {
	var v struct {
		IntentContact string `json:"intent_contact"`
	}
	_ = json.Unmarshal(payload, &v)
	return strings.TrimSpace(v.IntentContact)
}

func (e *Executor) runMessaging(ctx context.Context, task *domain.Task, act *domain.MessagingAction, derived bool) (*worker.ExecutionResult, error) {
	log := e.Logger
	if log == nil {
		log = slog.Default()
	}
	if e.Gate == nil {
		return fail(errors.New("permissions are not configured on this host, so nothing outward can run"), false)
	}
	if e.WhatsApp == nil {
		return fail(errors.New("this host has no way to reach WhatsApp"), false)
	}

	class := policy.Read
	if act.Outward() {
		class = policy.Send
	}
	target := ""
	if act.Op != domain.MessagingUnread {
		target = act.Target()
	}
	app := act.Channel
	if app == "" {
		app = "whatsapp"
	}
	action := policy.Action{Capability: domain.HostCapMessaging, App: app, Contact: target, Class: class}
	intent := policy.Intent{Capability: domain.HostCapMessaging, App: app, Class: class, Contact: target}
	if derived {
		// Written by an agent from text: only the contact the owner named themselves counts as intended.
		intent.Contact = intentContact(task.InputPayload)
	}

	if err := e.Gate.Require(task.ID.String(), action, intent); err != nil {
		switch {
		case gateway.IsDenied(err):
			var d *gateway.ErrDenied
			errors.As(err, &d)
			return fail(fmt.Errorf("your permission settings do not allow this: %s", reasons(d.Decision)), false)
		case gateway.IsNeedsApproval(err):
			if !worker.ApprovedActionsFrom(ctx)[act.ApprovalActionType()] {
				var n *gateway.ErrNeedsApproval
				errors.As(err, &n)
				return e.askOwner(task, act, n.Decision), nil
			}
			log.Info("owner has approved this exact action", "task_id", task.ID)
		}
	}

	res, err := e.WhatsApp.Do(ctx, act)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return fail(explain(err), false)
	}
	return success(act, res), nil
}

func reasons(d policy.Decision) string {
	if len(d.Reasons) == 0 {
		return "refused"
	}
	return strings.Join(d.Reasons, "; ")
}

// askOwner pauses the step with an approval bound to this exact action.
func (e *Executor) askOwner(task *domain.Task, act *domain.MessagingAction, d policy.Decision) *worker.ExecutionResult {
	risk := domain.ApprovalRiskMedium
	if act.Outward() {
		risk = domain.ApprovalRiskHigh
	}
	payload, _ := json.Marshal(map[string]any{
		"digest": act.Digest(), "channel": act.Channel, "op": act.Op, "contact": act.Target(),
		"text": act.Text, "prefer": act.Prefer, "why_asked": d.Reasons,
	})
	return &worker.ExecutionResult{
		ExecutionID: uuid.New(), ProviderName: "hands", Status: "AWAITING_APPROVAL",
		RequiresApproval: &domain.Approval{
			ID: uuid.New(), UserID: task.UserID, TaskID: task.ID,
			ActionType: act.ApprovalActionType(), RiskLevel: risk, Summary: act.Summary(), ActionPayload: payload,
		},
	}
}

// explain turns a driver error into what the owner should do about it.
func explain(err error) error {
	switch {
	case errors.Is(err, whatsapp.ErrUnconfirmed):
		return fmt.Errorf("%w. It may or may not have been delivered, so Griffin will not send it again: check the chat before retrying", err)
	case errors.Is(err, whatsapp.ErrNotReady):
		return fmt.Errorf("could not reach WhatsApp on any of your devices: %w", err)
	}
	return err
}

func success(act *domain.MessagingAction, res *whatsapp.Result) *worker.ExecutionResult {
	summary := summarize(act, res)
	out, _ := json.Marshal(map[string]any{
		"response": summary, "channel": act.Channel, "op": act.Op, "contact": act.Target(),
		"via": res.Via, "sent": res.Sent, "messages": res.Messages, "chats": res.Chats, "notes": res.Notes,
	})
	return &worker.ExecutionResult{
		ExecutionID: uuid.New(), ProviderName: "hands/" + res.Via, Status: "SUCCESS", Output: out, TextOutput: summary,
	}
}

func summarize(act *domain.MessagingAction, res *whatsapp.Result) string {
	var b strings.Builder
	switch act.Op {
	case domain.MessagingSend:
		fmt.Fprintf(&b, "Sent your WhatsApp message to %s (via %s):\n\n%s", act.Target(), res.Via, act.Text)
	case domain.MessagingReadRecent:
		if len(res.Messages) == 0 {
			fmt.Fprintf(&b, "No messages found in the chat with %s.", act.Target())
			break
		}
		fmt.Fprintf(&b, "Last %d messages with %s (via %s):\n", len(res.Messages), act.Target(), res.Via)
		for _, m := range res.Messages {
			who := act.Target()
			if m.From == "me" {
				who = "You"
			}
			fmt.Fprintf(&b, "\n%s: %s", who, m.Text)
		}
	case domain.MessagingUnread:
		if len(res.Chats) == 0 {
			b.WriteString("No unread WhatsApp chats.")
			break
		}
		fmt.Fprintf(&b, "%d chats with unread messages (via %s):\n", len(res.Chats), res.Via)
		for _, c := range res.Chats {
			fmt.Fprintf(&b, "\n%s (%d unread)", c.Name, c.Unread)
			if c.Preview != "" {
				fmt.Fprintf(&b, ": %s", c.Preview)
			}
		}
	}
	for _, n := range res.Notes {
		fmt.Fprintf(&b, "\n\nNote: %s.", strings.TrimRight(n, "."))
	}
	return b.String()
}

func (e *Executor) runDesktop(ctx context.Context, task *domain.Task, da *domain.DesktopAction) (*worker.ExecutionResult, error) {
	if e.Desktop == nil {
		return fail(errors.New("desktop operations are not supported on this host"), false)
	}
	if desktop.IsPaymentTarget(da.App) {
		return fail(fmt.Errorf("actions targeting payment or banking applications are strictly blocked for security"), false)
	}
	switch da.Op {
	case domain.DesktopOpMedia:
		res, err := e.Desktop.Media(ctx, desktop.MediaOp(da.MediaOp), da.Player)
		if err != nil {
			return fail(err, false)
		}
		raw, _ := json.Marshal(res)
		return &worker.ExecutionResult{
			ExecutionID:  uuid.New(),
			ProviderName: "hands-desktop",
			Status:       "SUCCESS",
			Output:       raw,
			TextOutput:   res.Message,
		}, nil
	case domain.DesktopOpLaunch:
		msg, err := e.Desktop.LaunchApp(ctx, da.App)
		if err != nil {
			return fail(err, false)
		}
		raw, _ := json.Marshal(map[string]any{"status": "launched", "message": msg})
		return &worker.ExecutionResult{
			ExecutionID:  uuid.New(),
			ProviderName: "hands-desktop",
			Status:       "SUCCESS",
			Output:       raw,
			TextOutput:   msg,
		}, nil
	case domain.DesktopOpOpenURL:
		msg, err := e.Desktop.OpenURL(ctx, da.URL)
		if err != nil {
			return fail(err, false)
		}
		raw, _ := json.Marshal(map[string]any{"status": "opened", "message": msg})
		return &worker.ExecutionResult{
			ExecutionID:  uuid.New(),
			ProviderName: "hands-desktop",
			Status:       "SUCCESS",
			Output:       raw,
			TextOutput:   msg,
		}, nil
	case domain.DesktopOpEnv:
		raw, _ := json.Marshal(e.Desktop.Env)
		return &worker.ExecutionResult{
			ExecutionID:  uuid.New(),
			ProviderName: "hands-desktop",
			Status:       "SUCCESS",
			Output:       raw,
			TextOutput:   fmt.Sprintf("Host OS: %s, Distro: %s, Desktop: %s", e.Desktop.Env.OS, e.Desktop.Env.Distro, e.Desktop.Env.Desktop),
		}, nil
	case domain.DesktopOpScreenshot:
		target := da.Target
		if target == "" {
			target = "screen"
		}
		res, err := e.Desktop.Screenshot(ctx, target, da.SavePath)
		if err != nil {
			return fail(err, false)
		}
		raw, _ := json.Marshal(res)
		return &worker.ExecutionResult{
			ExecutionID:  uuid.New(),
			ProviderName: "hands-desktop",
			Status:       "SUCCESS",
			Output:       raw,
			TextOutput:   fmt.Sprintf("Captured %s screenshot to %s (%d bytes).", res.Target, res.Path, res.Size),
		}, nil
	default:
		return fail(fmt.Errorf("unsupported desktop op: %s", da.Op), false)
	}
}

func (e *Executor) askOwnerShell(task *domain.Task, act *domain.ShellAction, reason string) *worker.ExecutionResult {
	payload, _ := json.Marshal(map[string]any{
		"shell":     act,
		"why_asked": reason,
	})
	return &worker.ExecutionResult{
		ExecutionID: uuid.New(), ProviderName: "hands-shell", Status: "AWAITING_APPROVAL",
		RequiresApproval: &domain.Approval{
			ID: uuid.New(), UserID: task.UserID, TaskID: task.ID,
			ActionType: act.ApprovalActionType(), RiskLevel: domain.ApprovalRiskHigh, Summary: act.Summary(), ActionPayload: payload,
		},
	}
}

// runShell runs a laptop shell, terminal or app action. The step must itself declare the capability its op needs,
// so a payload cannot reach shell hands through a host that was only granted something weaker.
func (e *Executor) runShell(ctx context.Context, task *domain.Task, sa *domain.ShellAction) (*worker.ExecutionResult, error) {
	if e.Shell == nil {
		return fail(errors.New("shell and terminal control is not switched on for this host"), false)
	}
	need := sa.Op.RequiredCapability()
	declared := false
	for _, c := range domain.RequiredCapabilities(task.InputPayload) {
		if c == need {
			declared = true
		}
	}
	if !declared {
		return fail(fmt.Errorf("a %s step must declare the %q capability", sa.Op, need), false)
	}

	var text string
	var err error
	if worker.ApprovedActionsFrom(ctx)[sa.ApprovalActionType()] {
		text, err = e.Shell.DoWithoutGate(ctx, sa)
	} else {
		text, err = e.Shell.Do(ctx, sa)
	}
	if err != nil {
		if errors.Is(err, system1.ErrGateHold) {
			return e.askOwnerShell(task, sa, err.Error()), nil
		}
		return fail(err, false)
	}
	raw, _ := json.Marshal(map[string]any{"status": "done", "op": sa.Op, "text": text})
	return &worker.ExecutionResult{ExecutionID: uuid.New(), ProviderName: "hands-shell", Status: "SUCCESS", Output: raw, TextOutput: text}, nil
}

func (e *Executor) runKnowledgeSearch(ctx context.Context, ks *domain.KnowledgeSearchAction) (*worker.ExecutionResult, error) {
	if e.KnowledgeSearch == nil {
		return fail(errors.New("local knowledge index is not configured on this host"), false)
	}
	hits, err := e.KnowledgeSearch(ctx, ks.Query, ks.K)
	if err != nil {
		return fail(err, false)
	}
	var sb strings.Builder
	for i, h := range hits {
		fmt.Fprintf(&sb, "%d. [%s] %s: %s\n", i+1, h.Kind, h.Path, strings.TrimSpace(h.Snippet))
	}
	summary := strings.TrimSpace(sb.String())
	if summary == "" {
		summary = "No matching snippets found."
	}
	raw, _ := json.Marshal(map[string]any{
		"status":   "done",
		"snippets": hits,
		"response": summary,
	})
	return &worker.ExecutionResult{
		ExecutionID:  uuid.New(),
		ProviderName: "hands-knowledge",
		Status:       "SUCCESS",
		Output:       raw,
		TextOutput:   summary,
	}, nil
}

func (e *Executor) runLocalLLM(ctx context.Context, act *domain.LocalLLMAction) (*worker.ExecutionResult, error) {
	if e.LocalLLM == nil {
		return fail(errors.New("local_llm is not configured on this host"), true)
	}
	res, err := e.LocalLLM.Run(ctx, act)
	if err != nil {
		return fail(err, true)
	}
	raw, _ := json.Marshal(map[string]any{
		"status":   "done",
		"engine":   "ollama",
		"model":    res.Model,
		"response": res.Output,
		"usage": map[string]any{
			"input_tokens":  res.InputTokens,
			"output_tokens": res.OutputTokens,
			"duration_ms":   res.DurationMS,
			"vram_peak_mb":  res.VRAMPeakMB,
			"energy_j":      res.EnergyJ,
			"flops_est":     res.FLOPsEst,
			"cost_usd":      0,
		},
	})
	return &worker.ExecutionResult{
		ExecutionID:  uuid.New(),
		ProviderName: "ollama",
		Status:       "SUCCESS",
		Output:       raw,
		TextOutput:   res.Output,
	}, nil
}
