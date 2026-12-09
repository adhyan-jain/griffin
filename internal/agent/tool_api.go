package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/griffin/core/internal/domain"
	"github.com/griffin/core/internal/provider/gemini"
)

// ToolInfo describes one tool for an outside caller (the MCP server).
type ToolInfo struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"input_schema"`
}

// ToolList lists the registry's tools with their argument schemas.
func (a *Agent) ToolList() []ToolInfo {
	out := make([]ToolInfo, 0)
	for _, name := range a.Registry.Names() {
		t := a.Registry.Get(name)
		schema := t.Schema
		if props, ok := schema["properties"].(map[string]any); !ok || len(props) == 0 {
			schema = map[string]any{"type": "object", "properties": map[string]any{}}
		}
		out = append(out, ToolInfo{Name: t.Name, Description: t.Description, InputSchema: schema})
	}
	return out
}

// TaskConversationID is the store conversation that holds what one task's tool calls have seen, so ids shown by a
// list tool stay usable by later calls of the same task and never leak to another task.
func TaskConversationID(taskID uuid.UUID) uuid.UUID {
	return uuid.NewSHA1(uuid.NameSpaceOID, []byte("agent-tools-task:"+taskID.String()))
}

// RunTool runs one tool for a task on behalf of a model run elsewhere (a laptop or EC2 model task).
// When task is a JJ TURN created by the chat handler (kind=="jj_turn", manager_domain JJ, title prefix "JJ TURN - ",
// and a matching agent-store user turn in that conversation), Origin is OriginOwnerChat and the conversation is the
// chat's own conversation_id. Otherwise, Origin is OriginScheduled and the conversation is scoped to the task.
func (a *Agent) RunTool(ctx context.Context, task *domain.Task, name string, args json.RawMessage) (map[string]any, error) {
	if task == nil {
		return nil, fmt.Errorf("task cannot be nil")
	}
	if a.Registry.Get(name) == nil {
		return nil, fmt.Errorf("unknown tool %q", name)
	}
	var m map[string]any
	if len(args) > 0 && string(args) != "null" {
		if err := json.Unmarshal(args, &m); err != nil {
			return map[string]any{"error": "bad arguments: " + err.Error()}, nil
		}
	}

	convID := TaskConversationID(task.ID)
	origin := OriginScheduled

	// Check if this task is a JJ TURN created by the chat handler
	var p struct {
		Kind           string `json:"kind"`
		ConversationID string `json:"conversation_id"`
		Message        string `json:"message"`
	}
	isJJ := task.ManagerDomain == "JJ" &&
		strings.HasPrefix(task.Title, "JJ TURN - ") &&
		len(task.InputPayload) > 0 &&
		json.Unmarshal(task.InputPayload, &p) == nil &&
		p.Kind == "jj_turn"

	if isJJ {
		if targetConv, err := uuid.Parse(p.ConversationID); err == nil && targetConv != uuid.Nil {
			convID = targetConv
		}
		// Check for matching agent-store user turn in that conversation
		if recent, err := a.Store.RecentTurns(ctx, task.UserID, convID, 12); err == nil {
			for _, t := range recent {
				if t.Role == "user" && strings.TrimSpace(t.Text) == strings.TrimSpace(p.Message) {
					origin = OriginOwnerChat
					break
				}
			}
		}
	}

	conv, err := a.Store.GetConversation(ctx, task.UserID, convID)
	if err != nil {
		return nil, err
	}
	if conv == nil {
		conv = &Conversation{ID: convID, UserID: task.UserID}
	}
	if conv.WorkingSet.TaskTurns == nil {
		conv.WorkingSet.TaskTurns = make(map[string]*TaskTurnState)
	}

	taskKey := task.ID.String()
	state, ok := conv.WorkingSet.TaskTurns[taskKey]
	if !ok || state == nil {
		state = &TaskTurnState{}
		conv.WorkingSet.TaskTurns[taskKey] = state
	}

	rs := &run{
		call: &Call{
			UserID: task.UserID,
			Origin: origin,
			Now:    a.now(),
			TurnID: uuid.New(),
			conv:   conv,
		},
		sawUntrusted: state.SawUntrusted,
		actions:      state.Actions,
	}
	rs.evidence.WriteString(state.Evidence)

	resp := a.execute(ctx, rs, gemini.FunctionCall{Name: name, Args: m})

	state.SawUntrusted = rs.sawUntrusted
	state.Actions = rs.actions
	state.Evidence = rs.evidence.String()

	if err := a.Store.SaveConversation(context.WithoutCancel(ctx), conv); err != nil {
		return nil, err
	}
	return resp, nil
}

// CompleteJJTurn validates the output of a completed JJ turn against evidence recorded during tool calls,
// drops unsupported statements, appends the assistant turn to the conversation, and returns the grounded
// output payload with actions.
func (a *Agent) PrepareJJTurn(ctx context.Context, task *domain.Task, rawOutput json.RawMessage) (json.RawMessage, func(context.Context) error, error) {
	var p struct {
		Kind           string `json:"kind"`
		ConversationID string `json:"conversation_id"`
		Message        string `json:"message"`
	}
	if len(task.InputPayload) > 0 {
		_ = json.Unmarshal(task.InputPayload, &p)
	}
	convID, err := uuid.Parse(p.ConversationID)
	if err != nil || convID == uuid.Nil {
		convID = TaskConversationID(task.ID)
	}

	var out struct {
		Response string `json:"response"`
	}
	_ = json.Unmarshal(rawOutput, &out)
	reply := strings.TrimSpace(out.Response)
	if reply == "" {
		reply = strings.TrimSpace(string(rawOutput))
	}

	conv, err := a.Store.GetConversation(ctx, task.UserID, convID)
	if err != nil {
		return nil, nil, err
	}

	var actions []Action
	var evidence string
	if conv != nil && conv.WorkingSet.TaskTurns != nil {
		if st := conv.WorkingSet.TaskTurns[task.ID.String()]; st != nil {
			actions = st.Actions
			evidence = st.Evidence

		}
	}

	// 1. Run the existing grounding checker on agy's text against the tool outputs and actions.
	// On a violation, drop unsupported sentences and add the note.
	vs := Check(reply, actions, evidence)
	if len(vs) > 0 {
		a.log().Warn("CompleteJJTurn: dropping unsupported sentences", "task_id", task.ID, "violations", len(vs))
		reply = DropUnsupported(reply, vs)
	}

	// 2. Append the assistant turn (text plus actions) to the conversation.
	turnID := uuid.NewSHA1(uuid.NameSpaceOID, []byte("jj-turn-result:"+task.ID.String()))
	turn := &Turn{
		ID:             turnID,
		ConversationID: convID,
		UserID:         task.UserID,
		Role:           "assistant",
		Text:           reply,
		Actions:        actions,
	}
	// 3. Set output_payload = {"response": <checked text>, "actions": [...]}
	actionViews := make([]ActionView, len(actions))
	for i, act := range actions {
		actionViews[i] = act.View()
	}
	result, _ := json.Marshal(map[string]any{
		"response": reply,
		"actions":  actionViews,
	})
	publish := func(ctx context.Context) error {
		if err := a.Store.AppendTurn(ctx, turn); err != nil {
			return err
		}
		if conv != nil && conv.WorkingSet.TaskTurns[task.ID.String()] != nil {
			delete(conv.WorkingSet.TaskTurns, task.ID.String())
			return a.Store.SaveConversation(ctx, conv)
		}
		return nil
	}
	return result, publish, nil
}

// FailJJTurn handles failure (agy error, timeout, or lease expiry) by running the Gemini fallback:
// JJAgent.Run with the same conversation and message under a deadline of at most 20s.
// If that also fails, completes the turn with:
// "JJ couldn't reach Antigravity (<short reason>) and the Gemini fallback is out of quota until <reset time>."
func (a *Agent) FailJJTurn(ctx context.Context, task *domain.Task, reason string) (json.RawMessage, error) {
	var p struct {
		Kind           string `json:"kind"`
		ConversationID string `json:"conversation_id"`
		Message        string `json:"message"`
	}
	if len(task.InputPayload) > 0 {
		_ = json.Unmarshal(task.InputPayload, &p)
	}
	convID, err := uuid.Parse(p.ConversationID)
	if err != nil || convID == uuid.Nil {
		convID = TaskConversationID(task.ID)
	}
	msg := p.Message
	if msg == "" {
		msg = task.Goal
	}

	fallbackCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	res, runErr := a.Run(fallbackCtx, Input{
		UserID:         task.UserID,
		ConversationID: convID,
		Message:        msg,
		Origin:         OriginOwnerChat,
	})
	if runErr == nil && res != nil {
		out, _ := json.Marshal(map[string]any{
			"response": res.Reply,
			"actions":  res.Actions,
		})
		return out, nil
	}

	// If fallback also fails, construct clear quota/failure reply
	shortReason := strings.TrimSpace(reason)
	if shortReason == "" {
		shortReason = "timeout or error"
	}
	reply := fmt.Sprintf("JJ couldn't reach Antigravity (%s) and the Gemini fallback failed: %v", shortReason, runErr)

	if qe, ok := gemini.AsQuotaExhausted(runErr); ok && qe != nil {
		resetTimeStr := qe.ResetTime.UTC().Format("15:04:05 UTC")
		reply = fmt.Sprintf("JJ couldn't reach Antigravity (%s) and the Gemini fallback is out of quota until %s.", shortReason, resetTimeStr)
	}

	// Append assistant turn explaining the failure
	turnID := uuid.NewSHA1(uuid.NameSpaceOID, []byte("jj-turn-fail:"+task.ID.String()))
	_ = a.Store.AppendTurn(ctx, &Turn{
		ID:             turnID,
		ConversationID: convID,
		UserID:         task.UserID,
		Role:           "assistant",
		Text:           reply,
	})

	out, _ := json.Marshal(map[string]any{
		"response": reply,
		"actions":  []ActionView{},
	})
	return out, nil
}

// CompleteAgentJob posts the finished job report to the origin chat.
func (a *Agent) CompleteAgentJob(ctx context.Context, task *domain.Task, output json.RawMessage) error {
	var p domain.AgentJobPayload
	if err := json.Unmarshal(task.InputPayload, &p); err != nil || p.OriginConversation == "" {
		return nil
	}
	origin, err := uuid.Parse(p.OriginConversation)
	if err != nil {
		return nil
	}
	var out struct {
		Response string `json:"response"`
	}
	text := "Job done."
	if json.Unmarshal(output, &out) == nil && strings.TrimSpace(out.Response) != "" {
		text = "Job done: " + strings.TrimSpace(out.Response)
	} else if len(output) > 0 && string(output) != "{}" {
		text = "Job done: " + string(output)
	}
	id := uuid.NewSHA1(uuid.NameSpaceOID, []byte("agent-job-result:"+task.ID.String()))
	return a.Store.AppendTurn(context.WithoutCancel(ctx), &Turn{
		ID:             id,
		ConversationID: origin,
		UserID:         task.UserID,
		Role:           "assistant",
		Text:           text,
	})
}

// FailAgentJob posts the failed job notice to the origin chat.
func (a *Agent) FailAgentJob(ctx context.Context, task *domain.Task, reason string) error {
	var p domain.AgentJobPayload
	if err := json.Unmarshal(task.InputPayload, &p); err != nil || p.OriginConversation == "" {
		return nil
	}
	origin, err := uuid.Parse(p.OriginConversation)
	if err != nil {
		return nil
	}
	text := "Job failed: " + reason
	id := uuid.NewSHA1(uuid.NameSpaceOID, []byte("agent-job-result:"+task.ID.String()))
	return a.Store.AppendTurn(context.WithoutCancel(ctx), &Turn{
		ID:             id,
		ConversationID: origin,
		UserID:         task.UserID,
		Role:           "assistant",
		Text:           text,
	})
}
