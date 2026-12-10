package agent

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
)

var ist = func() *time.Location {
	if l, err := time.LoadLocation("Asia/Kolkata"); err == nil {
		return l
	}
	return time.FixedZone("IST", 5*3600+1800)
}()

// IST is the owner's time zone.
func IST() *time.Location { return ist }

// systemPrompt is the context the model sees every turn: the time in IST, who the owner is, what JJ remembers,
// the conversation summary and the ids already shown. It states facts; the guards are in code.
func (a *Agent) systemPrompt(ctx context.Context, conv *Conversation, rs *run, now time.Time) string {
	var b strings.Builder
	b.WriteString("You are JJ, the owner's assistant inside Griffin. Do things by calling tools; answer in a few short plain sentences. ")
	b.WriteString("Say only what tool results show. If no tool fits the request, call no_tool_fits and tell the owner you cannot do that yet.\n\n")
	b.WriteString("Now (IST): " + now.In(ist).Format("Monday 2 January 2006, 3:04 pm") + " (" + now.In(ist).Format("2006-01-02") + ")\n")
	if a.MemoryDocs != nil {
		soul, userDoc, memDoc := a.MemoryDocs.TriadForPrompt(ctx, conv.UserID)
		if soul != "" {
			b.WriteString("\nPersona (SOUL.md):\n" + truncate(soul, 2500) + "\n")
		}
		if userDoc != "" {
			b.WriteString("\nOwner profile (USER.md):\n" + truncate(userDoc, 2500) + "\n")
		}
		if memDoc != "" {
			b.WriteString("\nMemory notes (MEMORY.md):\n" + truncate(memDoc, 2500) + "\n")
		}
	} else if a.Profile != nil {
		if p := strings.TrimSpace(a.Profile(ctx, conv.UserID)); p != "" {
			b.WriteString("\nOwner profile:\n" + truncate(p, 2500) + "\n")
		}
	}
	if mem, err := a.Store.ListMemory(ctx, conv.UserID, 20); err == nil && len(mem) > 0 {
		b.WriteString("\nThings the owner told you to remember (id: fact):\n")
		for _, m := range mem {
			b.WriteString(fmt.Sprintf("- %s: %s\n", m.ID, m.Fact))
			rs.call.conv.WorkingSet.mark(m.ID.String())
		}
	}
	if s := strings.TrimSpace(conv.Summary); s != "" {
		b.WriteString("\nSummary of the earlier conversation:\n" + s + "\n")
	}
	return b.String()
}

// BrainContext builds the prompt context for an external brain (Antigravity on EC2/laptop):
// system prompt (IST time, owner profile, memory facts, conversation summary) plus recent turns.
func (a *Agent) BrainContext(ctx context.Context, userID, convID uuid.UUID) (string, error) {
	conv, err := a.Store.GetConversation(ctx, userID, convID)
	if err != nil {
		return "", err
	}
	if conv == nil {
		conv = &Conversation{ID: convID, UserID: userID}
	}
	now := a.now()
	rs := &run{call: &Call{UserID: userID, Origin: OriginOwnerChat, Now: now, TurnID: uuid.New(), conv: conv}}
	sys := a.systemPrompt(ctx, conv, rs, now)

	var b strings.Builder
	b.WriteString(sys)

	recent, err := a.Store.RecentTurns(ctx, userID, convID, recentTurnCount)
	if err == nil && len(recent) > 0 {
		b.WriteString("\nRecent turns:\n")
		for _, t := range recent {
			speaker := "Owner"
			if t.Role == "assistant" {
				speaker = "JJ"
			}
			b.WriteString(fmt.Sprintf("%s: %s\n", speaker, truncate(t.Text, maxTurnChars)))
		}
	}
	return b.String(), nil
}

// RecordUserTurn saves a user turn to the conversation store without running the Gemini loop.
// Used when delegating a turn to the external brain.
func (a *Agent) RecordUserTurn(ctx context.Context, userID, convID uuid.UUID, message string) (uuid.UUID, error) {
	return a.RecordUserTurnWithIdempotency(ctx, userID, convID, message, nil)
}

// RecordUserTurnWithIdempotency persists the owner turn and its retry identity before
// the queued brain task is created, so a reloaded chat can recover that exact identity.
func (a *Agent) RecordUserTurnWithIdempotency(ctx context.Context, userID, convID uuid.UUID, message string, key *string) (uuid.UUID, error) {
	conv, err := a.Store.GetConversation(ctx, userID, convID)
	if err != nil {
		return uuid.Nil, err
	}
	if conv == nil {
		conv = &Conversation{ID: convID, UserID: userID}
		if err := a.Store.SaveConversation(ctx, conv); err != nil {
			return uuid.Nil, err
		}
	}
	turnID := uuid.New()
	idempotencyKey := ""
	if key != nil {
		idempotencyKey = *key
	}
	if err := a.Store.AppendTurn(ctx, &Turn{
		ID:             turnID,
		ConversationID: conv.ID,
		UserID:         userID,
		Role:           "user",
		Text:           message,
		IdempotencyKey: idempotencyKey,
	}); err != nil {
		return uuid.Nil, err
	}
	return turnID, nil
}
