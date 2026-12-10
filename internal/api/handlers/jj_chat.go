package handlers

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/griffin/core/internal/agent"
	"github.com/griffin/core/internal/api/httputil"
	"github.com/griffin/core/internal/api/middleware"
	"github.com/griffin/core/internal/domain"
	"github.com/griffin/core/internal/runner"
	"github.com/griffin/core/internal/service"
	"github.com/griffin/core/internal/system1"
)

const (
	chatMaxMessageChars = 8000
	chatMaxHistoryTurns = 10
	chatMaxTurnChars    = 2000
	chatMaxTitleChars   = 60
	chatMaxKeyChars     = 255

	capacityDetail = "AWS has no capacity for the worker instance right now; it will retry"
)

// ChatTaskStore is the slice of the task engine the chat endpoint needs.
type ChatTaskStore interface {
	CreateTask(ctx context.Context, task *domain.Task, dependencyIDs []uuid.UUID) (*domain.Task, error)
	GetTaskByIdempotencyKey(ctx context.Context, userID uuid.UUID, key string) (*domain.Task, error)
}

// ObjectiveSubmitter is the slice of the JJ orchestrator the chat endpoint needs.
type ObjectiveSubmitter interface {
	SubmitRequest(ctx context.Context, req *domain.UserRequest) (*domain.OrchestrationRecord, *domain.OrchestrationPlan, error)
	RunnableChildCount(ctx context.Context, orchID uuid.UUID) (int, error)
}

// outcomeWaker is implemented by runner.WakeupController; it lets the API say whether a start
// was signaled or skipped.
type outcomeWaker interface {
	Wake(ctx context.Context) (runner.WakeOutcome, error)
}

// JJChatHandler serves POST /api/v1/jj/messages: the single chat entry point. Conversational
// messages become one worker-executed chat task; objectives go through the orchestrator.
type JJChatHandler struct {
	phoneTarget        func(context.Context, uuid.UUID) (*domain.Host, string, error)
	tasks              ChatTaskStore
	objectives         ObjectiveSubmitter
	wakeup             RunnerWakeup
	scaleToZeroEnabled bool
	// profiles supplies the owner's chosen manager name; nil means the default name.
	profiles ProfileStore
	// threads enables follow-ups on an existing task; nil disables them.
	threads ThreadStore
	// deviceCheck says whether one of the owner's live devices covers these capabilities; nil skips the check.
	deviceCheck func(ctx context.Context, userID uuid.UUID, caps []string) bool
	commands    *service.VoiceCommands
	self        *service.SelfCommands
	brain       VoiceBrain
	classifier  *service.SmartClassifier
	// reminders makes "remind me to ..." into a timed push; nil leaves reminders to the normal path.
	reminders *service.Reminders
	// agent answers with typed tools before the old path; nil leaves chat as it was.
	agent ChatAgent
	// router provides fast system-1 domain routing.
	router *system1.Router
	// now is the clock; nil means time.Now.
	now func() time.Time
}

// WithRouter provides a custom or shared system-1 router.
func (h *JJChatHandler) WithRouter(r *system1.Router) *JJChatHandler {
	h.router = r
	return h
}

// WithCommands lets chat handle task listings, approvals, and steering directly.
func (h *JJChatHandler) WithCommands(c *service.VoiceCommands) *JJChatHandler {
	h.commands = c
	return h
}

// WithReminders lets chat set a reminder from "remind me to ... tomorrow at 12" without a model.
func (h *JJChatHandler) WithReminders(r *service.Reminders) *JJChatHandler {
	h.reminders = r
	return h
}

// WithSelfCommands lets the owner change Griffin from chat ("approve all pending", "cancel the Coy task"); the
// commands are read by fixed rules before any task is queued for a model.
func (h *JJChatHandler) WithSelfCommands(c *service.SelfCommands) *JJChatHandler {
	h.self = c
	return h
}

// WithBrain supplies fast LLM understanding for intent classification.
func (h *JJChatHandler) WithBrain(b VoiceBrain) *JJChatHandler {
	h.brain = b
	if b != nil {
		h.classifier = service.NewSmartClassifier(b)
	}
	return h
}

func (h *JJChatHandler) WithPhoneTarget(resolve func(context.Context, uuid.UUID) (*domain.Host, string, error)) {
	h.phoneTarget = resolve
}

// WithDeviceCheck lets the handler tell the owner when their request needs a device (the laptop's WhatsApp or web
// access, say) and none is online, instead of leaving the step to wait without a word.
func (h *JJChatHandler) WithDeviceCheck(f func(ctx context.Context, userID uuid.UUID, caps []string) bool) *JJChatHandler {
	h.deviceCheck = f
	return h
}

// missingDevices lists the capabilities the plan's steps need that no live device offers.
func (h *JJChatHandler) missingDevices(ctx context.Context, userID uuid.UUID, plan *domain.OrchestrationPlan) []string {
	if h.deviceCheck == nil || plan == nil {
		return nil
	}
	seen := map[string]bool{}
	var missing []string
	for _, step := range plan.PlanPayload.ChildTasks {
		req := domain.RequiredCapabilities(step.InputPayload)
		if len(req) == 0 || h.deviceCheck(ctx, userID, req) {
			continue
		}
		for _, c := range req {
			if !seen[c] {
				seen[c] = true
				missing = append(missing, c)
			}
		}
	}
	return missing
}

// deviceNote is what the owner reads when a device they need is offline.
func deviceNote(missing []string) map[string]any {
	what := map[string]string{
		domain.HostCapMessaging: "WhatsApp", domain.HostCapWeb: "Web search", domain.HostCapBrowser: "The browser", domain.HostCapFiles: "Your files",
		domain.HostCapShell: "Commands on your computer", domain.HostCapPhoneApps: "Your phone's apps", domain.HostCapSMS: "Text messages", domain.HostCapCalls: "Calls",
	}
	names := make([]string, 0, len(missing))
	for _, c := range missing {
		if n, ok := what[c]; ok {
			names = append(names, n)
		} else {
			names = append(names, c)
		}
	}
	return map[string]any{
		"capabilities": missing,
		"message": strings.Join(names, " and ") + " needs your laptop or phone running the Griffin host, and none is online right now. " +
			"I have made the plan and it will wait; start the host (see Devices) and it will carry on by itself.",
	}
}

// WithProfiles lets the handler address and answer as the manager the owner named.
func (h *JJChatHandler) WithProfiles(p ProfileStore) *JJChatHandler {
	h.profiles = p
	return h
}

// NewJJChatHandler constructs a JJChatHandler. objectives may be nil, in which case every
// message is handled as a conversation.
func NewJJChatHandler(tasks ChatTaskStore, objectives ObjectiveSubmitter, wakeup RunnerWakeup, scaleToZeroEnabled bool) *JJChatHandler {
	r, _ := system1.NewRouter()
	return &JJChatHandler{tasks: tasks, objectives: objectives, wakeup: wakeup, scaleToZeroEnabled: scaleToZeroEnabled, router: r}
}

type chatImageData struct {
	MimeType string `json:"mime_type"`
	Data     string `json:"data"` // base64
}

type chatTurn struct {
	Role   string          `json:"role"`
	Text   string          `json:"text"`
	Images []chatImageData `json:"images,omitempty"`
}

// JJMessageRequest is the POST /api/v1/jj/messages body.
type JJMessageRequest struct {
	Message        string              `json:"message"`
	ConversationID string              `json:"conversation_id,omitempty"`
	History        []chatTurn          `json:"history,omitempty"`
	Priority       domain.TaskPriority `json:"priority,omitempty"`
	IdempotencyKey *string             `json:"idempotency_key,omitempty"`
	// NewTask forces a fresh task even when the message looks like a continuation.
	NewTask bool `json:"new_task,omitempty"`
	// ContinueTaskID continues that finished task, as when the owner taps "continue in ..." on a suggestion.
	ContinueTaskID string          `json:"continue_task_id,omitempty"`
	Images         []chatImageData `json:"images,omitempty"`
}

type runnerOutcome struct {
	Wake   string `json:"wake"`
	Detail string `json:"detail,omitempty"`
}

func chatValidation(format string, args ...any) error {
	return fmt.Errorf("%w: %s", domain.ErrValidation, fmt.Sprintf(format, args...))
}

func truncateRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

// PostMessage handles POST /api/v1/jj/messages.
func (h *JJChatHandler) PostMessage(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		httputil.ErrorJSON(w, domain.ErrUnauthorized)
		return
	}

	var req JJMessageRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httputil.ErrorJSON(w, badRequestFromDecode(err))
		return
	}
	if headerKey := r.Header.Get("Idempotency-Key"); headerKey != "" && req.IdempotencyKey == nil {
		req.IdempotencyKey = &headerKey
	}
	if req.IdempotencyKey == nil {
		key := uuid.NewString()
		req.IdempotencyKey = &key
	}

	message := strings.TrimSpace(req.Message)
	switch {
	case message == "":
		httputil.ErrorJSON(w, chatValidation("message is required"))
		return
	case len([]rune(message)) > chatMaxMessageChars:
		httputil.ErrorJSON(w, chatValidation("message must be at most %d characters", chatMaxMessageChars))
		return
	}
	// The owner's aliases ("mummy" means "mom") are understood everywhere: rewrite them before anything reads the text.
	if h.commands != nil {
		message = h.commands.Expand(r.Context(), userID, message)
	}
	if err := domain.ValidatePriority(req.Priority); err != nil {
		httputil.ErrorJSON(w, err)
		return
	}
	if req.IdempotencyKey != nil && len(*req.IdempotencyKey) > chatMaxKeyChars {
		httputil.ErrorJSON(w, chatValidation("idempotency_key must be at most %d characters", chatMaxKeyChars))
		return
	}
	conversationID := uuid.New()
	if req.ConversationID != "" {
		if conversationID, err = uuid.Parse(req.ConversationID); err != nil {
			httputil.ErrorJSON(w, chatValidation("conversation_id must be a UUID"))
			return
		}
	}
	history, err := normalizeHistory(req.History)
	if err != nil {
		httputil.ErrorJSON(w, err)
		return
	}

	if agentWants(req, message) && domain.IsSpotifyLaunch(message) {
		h.launchSpotify(w, r, userID, conversationID, req.IdempotencyKey)
		return
	}
	if agentWants(req, message) {
		if query, ok := domain.SpotifyPlayQuery(message); ok {
			h.launchSpotifyPlay(w, r, userID, conversationID, query, req.IdempotencyKey)
			return
		}
	}
	managerName := ResolveManagerName(r.Context(), h.profiles, userID)
	var respExtra map[string]any
	if h.self != nil && !req.NewTask && h.runSelfCommand(w, r, userID, conversationID, message, managerName) {
		return
	}
	if h.reminders != nil && !req.NewTask && h.runReminder(w, r, userID, conversationID, message, managerName) {
		return
	}
	if h.agent != nil && agentWants(req, message) {
		if agent.LinkedInScanRequest(message) {
			if h.runAgent(w, r, userID, conversationID, message, managerName, req, history) {
				return
			}
			http.Error(w, "LinkedIn scan could not be queued; no other action was started.", http.StatusServiceUnavailable)
			return
		}
		// The configured chat agent (Bedrock) answers by default. The Antigravity brain turn takes confident
		// coding requests, and is otherwise only the fallback when the agent cannot answer.
		if h.isCodingRequest(message) && h.runBrainTurn(w, r, userID, conversationID, message, req) {
			return
		}
		if h.runAgent(w, r, userID, conversationID, message, managerName, req, history) {
			return
		}
		if h.runBrainTurn(w, r, userID, conversationID, message, req) {
			return
		}
	}
	// "Go ahead" after a discussion submits what the owner said in it as one objective.
	if h.objectives != nil && !req.NewTask && service.GoAhead(message) {
		roles, texts := make([]string, len(history)), make([]string, len(history))
		for i, t := range history {
			roles[i], texts[i] = t.Role, t.Text
		}
		if objective := service.DiscussedObjective(roles, texts); objective != "" {
			h.postObjectiveIn(w, r, userID, conversationID, objective, req, history, managerName, nil, nil)
			return
		}
	}
	if h.threads != nil && !req.NewTask {
		var handled bool
		if handled, respExtra = h.tryContinue(w, r, userID, message, req, managerName, history); handled {
			return
		}
	}
	// "Jarvis research X" is addressed to the manager; classify what was asked, but store the owner's own words.
	toClassify := message
	if stripped := service.StripLeadingName(message, managerName); stripped != "" {
		toClassify = stripped
	}

	// "Let's discuss it first": stay a conversation, propose a plan and wait for "go ahead".
	if !req.NewTask && service.DiscussFirst(toClassify) {
		var extra map[string]any
		if len(req.Images) > 0 {
			extra = map[string]any{"images": req.Images}
		}
		h.postConversationIn(w, r, userID, conversationID, message+service.DiscussHint, history, req.IdempotencyKey, managerName, extra, "Chat: ", respExtra)
		return
	}

	var intent service.ParsedIntent
	if h.classifier != nil {
		intent = h.classifier.Classify(r.Context(), toClassify)
	}

	if h.commands != nil && !req.NewTask {
		var cmd service.TaskCommand
		var isCmd bool
		if intent.Kind != service.IntentNone {
			cmd, isCmd = intent.ToTaskCommand()
		}
		if !isCmd {
			cmd = service.ParseTaskCommand(toClassify)
			isCmd = cmd.Kind != service.CmdNone
		}
		if isCmd {
			res, err := h.commands.Run(r.Context(), userID, cmd, true)
			if err == nil && !res.NotHandled {
				resp := map[string]any{
					"kind":            string(service.MessageKindConversation),
					"conversation_id": conversationID.String(),
					"response":        res.Reply,
				}
				if res.ConfirmToken != "" {
					resp["confirm_token"] = res.ConfirmToken
				}
				if res.Draft != "" {
					resp["draft"] = res.Draft
				}
				for k, v := range respExtra {
					resp[k] = v
				}
				httputil.JSON(w, http.StatusOK, resp)
				return
			}
		}
	}

	kind := service.MessageKindConversation
	reason := "default-conversation"
	if intent.Kind == service.IntentObjective || intent.Kind == service.IntentCreateTasks {
		kind = service.MessageKindObjective
		reason = intent.Reason
	} else if intent.Kind == "" {
		kind, reason = service.ClassifyMessageWithReason(toClassify)
	}
	if h.objectives == nil && len(intent.Tasks) == 0 {
		kind, reason = service.MessageKindConversation, "no-orchestrator"
	}
	slog.Info("jj chat: message classified", "user_id", userID, "conversation_id", conversationID, "kind", kind, "reason", reason, "extracted_tasks", len(intent.Tasks))

	if kind == service.MessageKindObjective || len(intent.Tasks) > 0 {
		h.postObjectiveIn(w, r, userID, conversationID, message, req, history, managerName, nil, respExtra, intent.Tasks...)
		return
	}
	var extra map[string]any
	if len(req.Images) > 0 {
		extra = map[string]any{"images": req.Images}
	}
	h.postConversationIn(w, r, userID, conversationID, message, history, req.IdempotencyKey, managerName, extra, "Chat: ", respExtra)
}

// runSelfCommand answers a self command ("approve all pending") at once and reports whether it did. It runs
// before the classifier and before any task is queued, so no model is involved in changing Griffin.
func (h *JJChatHandler) runSelfCommand(w http.ResponseWriter, r *http.Request, userID, conversationID uuid.UUID, message, managerName string) bool {
	text := message
	if stripped := service.StripLeadingName(message, managerName); stripped != "" {
		text = stripped
	}
	cmd := service.ParseSelfCommand(text)
	if cmd.Kind == service.SelfNone {
		return false
	}
	res, err := h.self.Run(r.Context(), userID, cmd)
	if err != nil {
		slog.Error("jj chat: self command failed", "user_id", userID, "command", string(cmd.Kind), "error", err)
		res = service.SelfResult{Handled: true, Reply: "I could not do that just now, so nothing was changed. Try again in a moment."}
	}
	if !res.Handled {
		return false
	}
	if res.Wake && h.wakeup != nil {
		wakeCtx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		_ = h.wakeup.TriggerWakeup(wakeCtx) // best-effort: the work is durably queued and the scheduler tick retries
		cancel()
	}
	httputil.JSON(w, http.StatusOK, map[string]any{
		"kind":            string(service.MessageKindConversation),
		"conversation_id": conversationID.String(),
		"response":        res.Reply,
	})
	return true
}

// runReminder handles "remind me to ..." in code: it resolves the time, makes the reminder and answers inline. When
// the message names no time it asks for one; the owner then sends the whole request again with a time.
func (h *JJChatHandler) runReminder(w http.ResponseWriter, r *http.Request, userID, conversationID uuid.UUID, message, managerName string) bool {
	text := message
	if stripped := service.StripLeadingName(message, managerName); stripped != "" {
		text = stripped
	}
	what, ok := domain.ParseReminder(text)
	if !ok {
		return false
	}
	now := time.Now()
	if h.now != nil {
		now = h.now()
	}
	reply := "When should I remind you to " + what + "? Send it again with a time, for example: tomorrow at 12 pm."
	if at, ok := domain.ResolveWhen(now, text); ok {
		if _, err := h.reminders.Create(r.Context(), userID, what, at); err != nil && !errors.Is(err, domain.ErrIdempotentConflict) {
			slog.Error("jj chat: could not create the reminder", "user_id", userID, "error", err)
			reply = "I could not set that reminder just now, so nothing was saved. Try again in a moment."
		} else {
			reply = "Done. I'll remind you to " + what + " " + domain.DescribeWhen(now, at) + "."
		}
	}
	httputil.JSON(w, http.StatusOK, map[string]any{
		"kind":            string(service.MessageKindConversation),
		"conversation_id": conversationID.String(),
		"response":        reply,
	})
	return true
}

func normalizeHistory(in []chatTurn) ([]chatTurn, error) {
	out := make([]chatTurn, 0, len(in))
	for i, t := range in {
		if t.Role != "user" && t.Role != "assistant" {
			return nil, chatValidation(`history[%d]: role %q is not valid; use "user" or "assistant"`, i, t.Role)
		}
		text := truncateRunes(strings.TrimSpace(t.Text), chatMaxTurnChars)
		if text == "" && len(t.Images) == 0 {
			continue
		}
		out = append(out, chatTurn{Role: t.Role, Text: text, Images: t.Images})
	}
	if len(out) > chatMaxHistoryTurns {
		out = out[len(out)-chatMaxHistoryTurns:]
	}
	return out, nil
}

// postConversationIn is postConversation for a message that may belong to a thread (extra holds the thread
// fields) and with its own title prefix.
func (h *JJChatHandler) postConversationIn(w http.ResponseWriter, r *http.Request, userID, conversationID uuid.UUID, message string, history []chatTurn, key *string, managerName string, extra map[string]any, titlePrefix string, respExtra map[string]any) {
	// A repeated idempotency key returns the original task; never a second one.
	if key != nil {
		if existing, err := h.tasks.GetTaskByIdempotencyKey(r.Context(), userID, *key); err == nil {
			h.writeDuplicate(w, existing, conversationID)
			return
		} else if !errors.Is(err, domain.ErrNotFound) {
			httputil.ErrorJSON(w, err)
			return
		}
	}

	body := map[string]any{
		"kind":            "chat",
		"conversation_id": conversationID.String(),
		"history":         history,
		"manager_name":    managerName,
	}
	for k, v := range extra {
		body[k] = v
	}
	payload, _ := json.Marshal(body)
	title := titlePrefix + truncateRunes(strings.Join(strings.Fields(message), " "), chatMaxTitleChars)
	task := &domain.Task{
		UserID:         userID,
		ManagerDomain:  "JJ",
		Title:          title,
		Goal:           message,
		InputPayload:   payload,
		Priority:       domain.TaskPriorityHighP1,
		MaxRetries:     domain.DefaultMaxRetries,
		IdempotencyKey: key,
	}
	created, err := h.tasks.CreateTask(r.Context(), task, nil)
	if err != nil {
		if key != nil && errors.Is(err, domain.ErrIdempotentConflict) { // lost a race with the same key
			if existing, gerr := h.tasks.GetTaskByIdempotencyKey(r.Context(), userID, *key); gerr == nil {
				h.writeDuplicate(w, existing, conversationID)
				return
			}
		}
		httputil.ErrorJSON(w, err)
		return
	}

	// The task is persisted; now wake the runner (never fails the request).
	runnerOut := h.wakeRunner(created.ID, 1)
	out := map[string]any{
		"kind":            string(service.MessageKindConversation),
		"conversation_id": conversationID.String(),
		"task_id":         created.ID.String(),
		"runner":          runnerOut,
	}
	for k, v := range respExtra {
		out[k] = v
	}
	httputil.JSON(w, http.StatusCreated, out)
}

func (h *JJChatHandler) launchSpotify(w http.ResponseWriter, r *http.Request, user, conversation uuid.UUID, key *string) {
	ctx := r.Context()
	if key != nil {
		scoped := fmt.Sprintf("phone-launch:%x", sha256.Sum256([]byte(*key)))
		key = &scoped
		if task, err := h.tasks.GetTaskByIdempotencyKey(ctx, user, *key); err == nil {
			h.writeDuplicate(w, task, conversation)
			return
		} else if !errors.Is(err, domain.ErrNotFound) {
			httputil.ErrorJSON(w, err)
			return
		}
	}
	var host *domain.Host
	note := "Phone control is unavailable."
	var err error
	if h.phoneTarget != nil {
		host, note, err = h.phoneTarget(ctx, user)
	}
	if err != nil {
		httputil.ErrorJSON(w, err)
		return
	}
	if host == nil {
		httputil.JSON(w, http.StatusOK, map[string]any{"kind": "conversation", "conversation_id": conversation, "response": note})
		return
	}
	intent := domain.PhoneLaunchIntent{Kind: "phone_app_launch", Package: domain.SpotifyPackage, WorkerID: host.WorkerID(), ConversationID: conversation, Requires: []string{domain.HostCapPhoneApps}}
	payload, _ := json.Marshal(intent)
	now := time.Now()
	if h.now != nil {
		now = h.now()
	}
	deadline := now.Add(domain.PhoneLaunchWindow)
	reason := "awaiting_device"
	task, err := h.tasks.CreateTask(ctx, &domain.Task{UserID: user, Title: "Open Spotify", Goal: "Launch Spotify on the selected Android phone", ManagerDomain: "personal_ops", Priority: domain.TaskPriorityHighP1, InputPayload: payload, IdempotencyKey: key, DeadlineAt: &deadline, WaitingReason: &reason}, nil)
	if errors.Is(err, domain.ErrIdempotentConflict) && key != nil {
		task, err = h.tasks.GetTaskByIdempotencyKey(ctx, user, *key)
		if err == nil {
			h.writeDuplicate(w, task, conversation)
			return
		}
	}
	if err != nil {
		httputil.ErrorJSON(w, err)
		return
	}
	httputil.JSON(w, http.StatusCreated, map[string]any{"kind": "conversation", "conversation_id": conversation, "task_id": task.ID, "response": "Waiting for " + host.Name + " to open Spotify. This request expires in two minutes.", "deadline_at": deadline})
}

func (h *JJChatHandler) launchSpotifyPlay(w http.ResponseWriter, r *http.Request, user, conversation uuid.UUID, query string, key *string) {
	ctx := r.Context()
	if key != nil {
		scoped := fmt.Sprintf("phone-spotify-play:%x", sha256.Sum256([]byte(*key)))
		key = &scoped
		if task, err := h.tasks.GetTaskByIdempotencyKey(ctx, user, *key); err == nil {
			h.writeDuplicate(w, task, conversation)
			return
		} else if !errors.Is(err, domain.ErrNotFound) {
			httputil.ErrorJSON(w, err)
			return
		}
	}
	if h.phoneTarget == nil {
		httputil.JSON(w, http.StatusOK, map[string]any{"kind": "conversation", "conversation_id": conversation, "response": "Phone control is unavailable."})
		return
	}
	host, note, err := h.phoneTarget(ctx, user)
	if err != nil {
		httputil.ErrorJSON(w, err)
		return
	}
	if host == nil {
		httputil.JSON(w, http.StatusOK, map[string]any{"kind": "conversation", "conversation_id": conversation, "response": note})
		return
	}
	payload, _ := json.Marshal(map[string]any{
		"kind": "phone_control", "target_worker": host.WorkerID(), "requires": []string{domain.HostCapPhoneApps},
		"phone_control": map[string]string{"action": "spotify_play", "query": query},
	})
	now := time.Now()
	if h.now != nil {
		now = h.now()
	}
	deadline := now.Add(domain.PhoneLaunchWindow)
	reason := "awaiting_device"
	title := "Play " + query + " on Spotify"
	task, err := h.tasks.CreateTask(ctx, &domain.Task{UserID: user, Title: title, Goal: title, ManagerDomain: "personal_ops", Priority: domain.TaskPriorityHighP1, InputPayload: payload, IdempotencyKey: key, DeadlineAt: &deadline, WaitingReason: &reason}, nil)
	if errors.Is(err, domain.ErrIdempotentConflict) && key != nil {
		task, err = h.tasks.GetTaskByIdempotencyKey(ctx, user, *key)
		if err == nil {
			h.writeDuplicate(w, task, conversation)
			return
		}
	}
	if err != nil {
		httputil.ErrorJSON(w, err)
		return
	}
	httputil.JSON(w, http.StatusCreated, map[string]any{"kind": "conversation", "conversation_id": conversation, "task_id": task.ID, "response": "Waiting for " + host.Name + " to play " + query + " on Spotify.", "deadline_at": deadline})
}

func (h *JJChatHandler) writeDuplicate(w http.ResponseWriter, existing *domain.Task, fallbackConv uuid.UUID) {
	conv := fallbackConv.String()
	var p struct {
		ConversationID string `json:"conversation_id"`
	}
	if json.Unmarshal(existing.InputPayload, &p) == nil && p.ConversationID != "" {
		conv = p.ConversationID
	}
	httputil.JSON(w, http.StatusOK, map[string]any{
		"kind":            string(service.MessageKindConversation),
		"conversation_id": conv,
		"task_id":         existing.ID.String(),
		"runner":          runnerOutcome{Wake: "skipped", Detail: "duplicate request; original task returned"},
	})
}

// postObjectiveIn is postObjective for a request that may belong to a thread (extra holds the thread fields).
func (h *JJChatHandler) postObjectiveIn(w http.ResponseWriter, r *http.Request, userID, conversationID uuid.UUID, message string, req JJMessageRequest, history []chatTurn, managerName string, extra map[string]any, respExtra map[string]any, tasks ...service.ExtractedTask) {
	ctxMap := map[string]any{"conversation_id": conversationID.String(), "source": "jj_messages", "manager_name": managerName}
	if len(history) > 0 {
		// A conversation that became work (for example a voice chat) carries what was already said.
		ctxMap["history"] = history
	}
	if len(req.Images) > 0 {
		ctxMap["images"] = req.Images
	}
	for k, v := range extra {
		ctxMap[k] = v
	}

	var domainRoute system1.Route
	if h.router != nil {
		domainRoute = h.router.Route(message)
	}
	if domainRoute.Confident {
		if _, exists := ctxMap["manager_domain"]; !exists {
			ctxMap["manager_domain"] = domainRoute.Domain
		}
	}

	// MULTI-TASK HANDLING: When 2 or more independent tasks are provided,
	// create separate, independent tasks for each one!
	if len(tasks) > 1 {
		var orchs []*domain.OrchestrationRecord
		var plans []*domain.OrchestrationPlan
		var createdTasks []*domain.Task
		totalRunnable := 0

		for _, t := range tasks {
			tGoal := strings.TrimSpace(t.Goal)
			if tGoal == "" {
				tGoal = strings.TrimSpace(t.Title)
			}
			if tGoal == "" {
				continue
			}

			tPriority := req.Priority
			if t.Priority.Valid() {
				tPriority = t.Priority
			}

			taskCtx := make(map[string]any, len(ctxMap)+2)
			for k, v := range ctxMap {
				taskCtx[k] = v
			}
			if t.ManagerDomain != "" {
				taskCtx["manager_domain"] = t.ManagerDomain
			} else if h.router != nil {
				tRoute := h.router.Route(tGoal)
				if tRoute.Confident {
					taskCtx["manager_domain"] = tRoute.Domain
					t.ManagerDomain = tRoute.Domain
				}
			}
			taskCtxPayload, _ := json.Marshal(taskCtx)

			if h.objectives != nil {
				orch, plan, err := h.objectives.SubmitRequest(r.Context(), &domain.UserRequest{
					UserID:      userID,
					RequestText: tGoal,
					Context:     taskCtxPayload,
					Priority:    tPriority,
				})
				if err != nil {
					slog.Warn("jj chat: failed to submit independent task", "goal", tGoal, "error", err)
					continue
				}
				orchs = append(orchs, orch)
				plans = append(plans, plan)
				if n, err := h.objectives.RunnableChildCount(r.Context(), orch.ID); err == nil {
					totalRunnable += n
				}
			} else if h.tasks != nil {
				title := strings.TrimSpace(t.Title)
				if title == "" {
					title = truncateRunes(tGoal, 60)
				}
				task := &domain.Task{
					UserID:        userID,
					Title:         title,
					Goal:          tGoal,
					ManagerDomain: t.ManagerDomain,
					Priority:      tPriority,
					Status:        domain.TaskStatusQueued,
					InputPayload:  taskCtxPayload,
				}
				created, err := h.tasks.CreateTask(r.Context(), task, nil)
				if err == nil {
					createdTasks = append(createdTasks, created)
					totalRunnable++
				}
			}
		}

		if len(orchs) > 0 || len(createdTasks) > 0 {
			var out runnerOutcome
			if totalRunnable > 0 && len(orchs) > 0 {
				out = h.wakeRunner(orchs[0].ID, totalRunnable)
			} else if totalRunnable > 0 && len(createdTasks) > 0 {
				out = h.wakeRunner(createdTasks[0].ID, totalRunnable)
			}

			var primaryOrch *domain.OrchestrationRecord
			var primaryPlan *domain.OrchestrationPlan
			if len(orchs) > 0 {
				primaryOrch = orchs[0]
			}
			if len(plans) > 0 {
				primaryPlan = plans[0]
			}

			body := map[string]any{
				"kind":            string(service.MessageKindObjective),
				"conversation_id": conversationID.String(),
				"orchestration":   primaryOrch,
				"plan":            primaryPlan,
				"orchestrations":  orchs,
				"plans":           plans,
				"tasks":           createdTasks,
				"runner":          out,
			}
			for k, v := range respExtra {
				body[k] = v
			}
			if primaryPlan != nil {
				if missing := h.missingDevices(r.Context(), userID, primaryPlan); len(missing) > 0 {
					body["needs_device"] = deviceNote(missing)
				}
			}
			httputil.JSON(w, http.StatusCreated, body)
			return
		}
	}

	// SINGLE TASK OR STANDARD WORKFLOW:
	reqText := message
	if len(tasks) == 1 {
		if tasks[0].ManagerDomain != "" {
			ctxMap["manager_domain"] = tasks[0].ManagerDomain
		} else if domainRoute.Confident {
			ctxMap["manager_domain"] = domainRoute.Domain
			tasks[0].ManagerDomain = domainRoute.Domain
		}
		if strings.TrimSpace(tasks[0].Goal) != "" {
			reqText = tasks[0].Goal
		}
	} else if len(tasks) == 0 && domainRoute.Confident {
		if _, exists := ctxMap["manager_domain"]; !exists {
			ctxMap["manager_domain"] = domainRoute.Domain
		}
	}
	ctxPayload, _ := json.Marshal(ctxMap)

	if h.objectives != nil {
		orch, plan, err := h.objectives.SubmitRequest(r.Context(), &domain.UserRequest{
			UserID:      userID,
			RequestText: reqText,
			Context:     ctxPayload,
			Priority:    req.Priority,
		})
		if err != nil {
			httputil.ErrorJSON(w, err)
			return
		}

		n, err := h.objectives.RunnableChildCount(r.Context(), orch.ID)
		var out runnerOutcome
		switch {
		case err != nil:
			slog.Warn("jj chat: could not determine runnable children; skipping wake", "orchestration_id", orch.ID, "error", err)
			out = runnerOutcome{Wake: "skipped", Detail: "could not determine runnable work; the scheduler will pick it up"}
		case n == 0:
			out = runnerOutcome{Wake: "skipped", Detail: "no runnable work was created"}
		default:
			out = h.wakeRunner(orch.ID, n)
		}

		body := map[string]any{
			"kind":            string(service.MessageKindObjective),
			"conversation_id": conversationID.String(),
			"orchestration":   orch,
			"plan":            plan,
			"runner":          out,
		}
		for k, v := range respExtra {
			body[k] = v
		}
		if missing := h.missingDevices(r.Context(), userID, plan); len(missing) > 0 {
			body["needs_device"] = deviceNote(missing)
		}
		httputil.JSON(w, http.StatusCreated, body)
		return
	}

	// If no orchestrator but task creation is requested, create directly in tasks store
	if h.tasks != nil && len(tasks) == 1 {
		title := strings.TrimSpace(tasks[0].Title)
		if title == "" {
			title = truncateRunes(reqText, 60)
		}
		mgrDomain := tasks[0].ManagerDomain
		if mgrDomain == "" && domainRoute.Confident {
			mgrDomain = domainRoute.Domain
		}
		task := &domain.Task{
			UserID:        userID,
			Title:         title,
			Goal:          reqText,
			ManagerDomain: mgrDomain,
			Priority:      req.Priority,
			Status:        domain.TaskStatusQueued,
			InputPayload:  ctxPayload,
		}
		created, err := h.tasks.CreateTask(r.Context(), task, nil)
		if err != nil {
			httputil.ErrorJSON(w, err)
			return
		}
		out := h.wakeRunner(created.ID, 1)
		body := map[string]any{
			"kind":            string(service.MessageKindObjective),
			"conversation_id": conversationID.String(),
			"task_id":         created.ID.String(),
			"runner":          out,
		}
		for k, v := range respExtra {
			body[k] = v
		}
		httputil.JSON(w, http.StatusCreated, body)
		return
	}

	h.postConversationIn(w, r, userID, conversationID, message, history, req.IdempotencyKey, managerName, nil, "Chat: ", respExtra)
}

// wakeRunner synchronously (bounded; Lambda freezes after the response) wakes a scale-to-zero
// runner. Failure is reported in the result, never as an error.
func (h *JJChatHandler) wakeRunner(subjectID uuid.UUID, runnable int) runnerOutcome {
	if !h.scaleToZeroEnabled || h.wakeup == nil {
		return runnerOutcome{Wake: "disabled", Detail: "scale-to-zero wake is not enabled"}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()

	outcome := runner.WakeSignaled
	var err error
	if ow, ok := h.wakeup.(outcomeWaker); ok {
		outcome, err = ow.Wake(ctx)
	} else {
		err = h.wakeup.TriggerWakeup(ctx)
	}
	if err != nil {
		slog.Error("jj chat: runner wake failed; scheduler tick will retry", "subject_id", subjectID, "runnable", runnable, "error", err)
		if errors.Is(err, runner.ErrInsufficientCapacity) || strings.Contains(err.Error(), "InsufficientInstanceCapacity") {
			return runnerOutcome{Wake: "failed", Detail: capacityDetail}
		}
		return runnerOutcome{Wake: "failed", Detail: "could not signal the worker; it will be retried"}
	}
	if outcome == runner.WakeSkipped {
		return runnerOutcome{Wake: "skipped", Detail: "worker is already running or was recently signaled"}
	}
	return runnerOutcome{Wake: "signaled"}
}

func getDurationEnv(key string, def time.Duration) time.Duration {
	if val := os.Getenv(key); val != "" {
		if d, err := time.ParseDuration(val); err == nil {
			return d
		}
		if sec, err := strconv.Atoi(val); err == nil {
			return time.Duration(sec) * time.Second
		}
	}
	return def
}

// isCodingRequest reports whether the system-1 router is confident the message is engineering work.
func (h *JJChatHandler) isCodingRequest(message string) bool {
	if h.router == nil {
		return false
	}
	route := h.router.Route(message)
	return route.Confident && route.Domain == "engineering"
}

func (h *JJChatHandler) runBrainTurn(w http.ResponseWriter, r *http.Request, userID, conversationID uuid.UUID, message string, req JJMessageRequest) bool {
	// 1. Decide whether any brain is reachable:
	//    - EC2 worker is warm (runner.WakeupController says runner state is Running or WarmingUp), OR
	//    - At least one live device host advertises HostCapJJBrain (deviceCheck(ctx, userID, ["jj_brain"]) == true).
	ec2Warm := false
	if inspector, ok := h.wakeup.(interface {
		GetRunnerState(context.Context) (runner.RunnerState, error)
	}); ok {
		st, err := inspector.GetRunnerState(r.Context())
		if err == nil && (st == runner.RunnerStateRunning || st == runner.RunnerStatePending) {
			ec2Warm = true
		}
	}
	laptopLive := h.deviceCheck != nil && h.deviceCheck(r.Context(), userID, []string{domain.HostCapJJBrain})
	if !ec2Warm && !laptopLive {
		return false
	}

	// 2. Check idempotency key; return existing task if found.
	if req.IdempotencyKey != nil {
		if existing, err := h.tasks.GetTaskByIdempotencyKey(r.Context(), userID, *req.IdempotencyKey); err == nil {
			h.writeDuplicate(w, existing, conversationID)
			return true
		} else if !errors.Is(err, domain.ErrNotFound) {
			httputil.ErrorJSON(w, err)
			return true
		}
	}

	// 3. Append the owner turn to the conversation store.
	if h.agent != nil {
		var recordErr error
		if recorder, ok := h.agent.(interface {
			RecordUserTurnWithIdempotency(context.Context, uuid.UUID, uuid.UUID, string, *string) (uuid.UUID, error)
		}); ok {
			_, recordErr = recorder.RecordUserTurnWithIdempotency(r.Context(), userID, conversationID, message, req.IdempotencyKey)
		} else {
			_, recordErr = h.agent.RecordUserTurn(r.Context(), userID, conversationID, message)
		}
		if recordErr != nil {
			slog.Warn("jj chat: could not record owner turn for brain", "error", recordErr)
		}
	}

	// 4. Build context payload.
	var contextPayload string
	if h.agent != nil {
		var err error
		contextPayload, err = h.agent.BrainContext(r.Context(), userID, conversationID)
		if err != nil {
			slog.Warn("jj chat: could not build brain context", "error", err)
		}
	}

	// 5. Compute host_not_before:
	now := time.Now().UTC()
	if h.now != nil {
		now = h.now().UTC()
	}
	grace := getDurationEnv("JJ_LAPTOP_GRACE", 8*time.Second)
	coldWait := getDurationEnv("JJ_EC2_COLD_WAIT", 0)

	var hostNotBefore time.Time
	var runnerOut runnerOutcome
	if ec2Warm {
		hostNotBefore = now.Add(grace)
	} else {
		hostNotBefore = now.Add(coldWait)
		runnerOut = h.wakeRunner(conversationID, 1)
	}

	// 6. Create task:
	//    title: "JJ TURN - " + truncate(message, 40)
	//    priority: domain.TaskPriorityCriticalP0
	//    manager_domain: "JJ"
	//    status: "QUEUED"
	//    requires: ["jj_brain"]
	//    input_payload: {kind: "jj_turn", conversation_id, message, context, host_not_before, requires: ["jj_brain"]}
	body := map[string]any{
		"kind":            "jj_turn",
		"conversation_id": conversationID.String(),
		"message":         message,
		"context":         contextPayload,
		"host_not_before": hostNotBefore.Format(time.RFC3339Nano),
		"requires":        []string{domain.HostCapJJBrain},
	}
	if h.router != nil {
		route := h.router.Route(message)
		if route.Confident {
			body["domain_hint"] = route.Domain
		}
	}
	payload, err := json.Marshal(body)
	if err != nil {
		httputil.ErrorJSON(w, err)
		return true
	}

	task := &domain.Task{
		UserID:         userID,
		ManagerDomain:  "JJ",
		Title:          "JJ TURN - " + truncateRunes(message, 40),
		Goal:           message,
		InputPayload:   payload,
		Priority:       domain.TaskPriorityCriticalP0,
		MaxRetries:     domain.DefaultMaxRetries,
		IdempotencyKey: req.IdempotencyKey,
	}

	created, err := h.tasks.CreateTask(r.Context(), task, nil)
	if err != nil {
		if req.IdempotencyKey != nil && errors.Is(err, domain.ErrIdempotentConflict) {
			if existing, gerr := h.tasks.GetTaskByIdempotencyKey(r.Context(), userID, *req.IdempotencyKey); gerr == nil {
				h.writeDuplicate(w, existing, conversationID)
				return true
			}
		}
		httputil.ErrorJSON(w, err)
		return true
	}

	// 7. Return HTTP 200 with {kind: "conversation", conversation_id: convID, task_id: task.ID}
	out := map[string]any{
		"kind":            string(service.MessageKindConversation),
		"conversation_id": conversationID.String(),
		"task_id":         created.ID.String(),
	}
	if runnerOut.Wake != "" {
		out["runner"] = runnerOut
	}
	httputil.JSON(w, http.StatusOK, out)
	return true
}
