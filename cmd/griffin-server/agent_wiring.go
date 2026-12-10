package main

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/griffin/core/internal/agent"
	"github.com/griffin/core/internal/api/handlers"
	"github.com/griffin/core/internal/config"
	"github.com/griffin/core/internal/database"
	"github.com/griffin/core/internal/domain"
	"github.com/griffin/core/internal/hands/web"
	"github.com/griffin/core/internal/inference"
	"github.com/griffin/core/internal/inference/bedrock"
	"github.com/griffin/core/internal/policy"
	"github.com/griffin/core/internal/provider/gemini"
	"github.com/griffin/core/internal/repository"
	"github.com/griffin/core/internal/service"
	"github.com/griffin/core/internal/storage"
)

// buildChatAgent registers execution tools even when inline inference is unavailable.
// External agent actions run from the engine's approval hook, so they execute only what the owner approved.
func buildChatAgent(cfg *config.Config, repoDB database.Querier, engine *service.TaskEngine, approvalRepo repository.ApprovalRepository,
	schedules repository.ScheduleRepository, reminders *service.Reminders, profiles *repository.OwnerProfileRepository, store *storage.StorageService, listings *repository.OpportunityRepository, extras chatExtras, permMemory *policy.Memory, userTxs ...*database.UserTxManager) handlers.ChatAgent {
	pg := agent.NewPGStore(repoDB)
	deps := agent.Deps{
		Tasks: engine, Routines: schedules, Reminders: reminders,
		Approvals:        chatApprovals{approvalRepo, engine},
		PermissionMemory: permMemory,
		Search:           web.SearcherFromEnv(), Fetch: web.NewFetcher(web.FetcherConfig{}), Store: pg,
		CheckLink: func(ctx context.Context, link string) service.PostingState {
			return service.CheckPosting(ctx, nil, link)
		},
	}
	deps.More = chatMoreDeps(cfg, repoDB, engine, store, listings, service.OwnerProfileWithLibrary{Structured: profiles}, extras)
	deps.Jobs = true // the agent_jobs tick operation runs them
	hostRepo := repository.NewPostgresHostRepository(repoDB)
	deps.PhoneLive = func(ctx context.Context, user uuid.UUID) bool {
		hosts, err := hostRepo.ListHosts(ctx, user)
		return err == nil && domain.AnyHostCovers(hosts, []string{domain.HostCapPhoneApps}, time.Now())
	}
	deps.BrainLive = func(ctx context.Context, user uuid.UUID) bool {
		hosts, err := hostRepo.ListHosts(ctx, user)
		return err == nil && domain.AnyHostCovers(hosts, []string{domain.HostCapJJBrain}, time.Now().UTC())
	}
	if listings != nil {
		deps.Listings = listings
	}
	if store != nil { // a nil *StorageService inside an interface would pass the nil check and panic
		lists := &service.TrackerLists{Store: store}
		if listings != nil {
			lists.Sync = &service.ListingSync{Listings: listings}
			deps.ListingsChanged = func(ctx context.Context, user uuid.UUID) { _ = lists.WriteListingsList(ctx, user) }
		}
		deps.Trackers, deps.Vault = lists, store
	}
	if extras.Roadblocks != nil {
		deps.Roadblocks = extras.Roadblocks
	}
	if extras.MemoryDocs != nil {
		deps.MemoryDocs = extras.MemoryDocs
	}
	if extras.UsageRepo != nil {
		deps.Usage = extras.UsageRepo
	}
	covers := func(ctx context.Context, user uuid.UUID, required []string) bool {
		hosts, err := hostRepo.ListHosts(ctx, user)
		return err == nil && domain.AnyHostCovers(hosts, required, time.Now().UTC())
	}
	deps.Covers = covers
	laptopTools := agent.NewLaptopTools(agent.LaptopDeps{Tasks: engine, Covers: covers})
	tools, err := agent.NewRegistry(append(agent.NewTools(deps), laptopTools...)...)
	if err != nil {
		panic("agent tools: " + err.Error()) // a duplicate or incomplete tool is a coding error
	}
	tools.Audit = engine.RecordOwnerCommand
	engine.OnActionDecided(tools.Decided)

	owner := service.OwnerProfileWithLibrary{Structured: profiles}
	if store != nil {
		owner.Library = (&service.TrackerLists{Store: store}).ProfileText
	}
	a := &agent.Agent{
		Store: pg, Registry: tools, Approvals: engine,
		PermissionMemory: permMemory,
		MemoryDocs:       extras.MemoryDocs,
		Profile: func(ctx context.Context, user uuid.UUID) string {
			p, err := owner.Latest(ctx, user)
			if err != nil || p == nil {
				return ""
			}
			return p.ContextBlock()
		},
	}
	if cfg.BedrockChatEnabled {
		a.NoProviderFallback = true
		var userTx *database.UserTxManager
		if len(userTxs) > 0 {
			userTx = userTxs[0]
		}
		model, err := newBedrockChatModel(cfg, repoDB, userTx)
		if err != nil {
			slog.Default().Error("Bedrock chat enabled but could not be initialized", "error", err)
			return a
		}
		a.Model = model
		a.Summarize = bedrockSummarizer(model)
		return a
	}
	if strings.TrimSpace(cfg.GeminiAPIKey) != "" {
		model := &gemini.Client{APIKey: cfg.GeminiAPIKey, Model: cfg.GeminiAgentModel, MaxOutputTokens: 1500, Fallback: gemini.DefaultFallbackModel}
		summariser := &gemini.Client{APIKey: cfg.GeminiAPIKey, Model: gemini.DefaultModel, MaxOutputTokens: 400}
		a.Model = agent.GeminiModel{Client: model}
		a.Summarize = func(ctx context.Context, previous string, turns []agent.Turn) (string, error) {
			var b strings.Builder
			for _, t := range turns {
				b.WriteString(t.Role + ": " + t.Text + "\n")
			}
			return summariser.Chat(ctx, "Update the running summary of a conversation between the owner and JJ. Keep names, decisions, open questions and ids the owner cares about; drop small talk. Reply with the new summary only, under 150 words.",
				[]gemini.Turn{{Role: "user", Text: "Previous summary:\n" + previous + "\n\nNew messages:\n" + b.String()}})
		}
	}
	return a
}

func newBedrockChatModel(cfg *config.Config, repoDB database.Querier, userTx *database.UserTxManager) (agent.Model, error) {
	const (
		approvedModelID = "global.amazon.nova-2-lite-v1:0"
		modelKey        = "bedrock:global.amazon.nova-2-lite-v1:0:standard-2026-12"
	)
	if repoDB == nil || userTx == nil || cfg.BedrockModelID != approvedModelID || cfg.BedrockCountModelID != "" || cfg.BedrockEffort != "" {
		return nil, errors.New("Bedrock chat requires the approved global Nova 2 Lite profile with no count-model or effort override, database, and isolated RLS transactions")
	}
	provider, err := bedrock.NewAgentAdapter(context.Background(), cfg.AWSRegion, approvedModelID, "", "")
	if err != nil {
		return nil, err
	}
	gateway := &inference.Gateway{
		Budget: repository.NewInferenceBudget(repoDB, userTx),
		Models: map[string]inference.Model{
			modelKey: {
				Provider:       provider,
				Price:          inference.Price{Version: "global-standard-2026-12", InputMicroUSDPerMillion: 330_000, OutputMicroUSDPerMillion: 2_750_000},
				MaxInputTokens: 200_000, MaxOutputTokens: 4096,
			},
		},
	}
	return bedrock.AgentModel{Gateway: gateway, Model: modelKey, MaxOutputTokens: 1500}, nil
}

func bedrockSummarizer(model agent.Model) func(context.Context, string, []agent.Turn) (string, error) {
	return func(ctx context.Context, previous string, turns []agent.Turn) (string, error) {
		if len(turns) == 0 {
			return previous, nil
		}
		var b strings.Builder
		for _, t := range turns {
			b.WriteString(t.Role + ": " + t.Text + "\n")
		}
		ctx = inference.WithIdentity(ctx, turns[0].UserID, uuid.New(), turns[0].ConversationID)
		reply, err := model.Generate(ctx,
			"Update the running summary of a conversation between the owner and JJ. Keep names, decisions, open questions and ids the owner cares about; drop small talk. Reply with the new summary only, under 150 words.",
			[]gemini.Content{{Role: "user", Parts: []gemini.Part{{Text: "Previous summary:\n" + previous + "\n\nNew messages:\n" + b.String()}}}}, nil)
		return reply.Text, err
	}
}

// chatApprovals joins the approval list (a repository) and the decision (the engine) for the agent's tools.
type chatApprovals struct {
	repo   repository.ApprovalRepository
	engine *service.TaskEngine
}

func (v chatApprovals) ListApprovals(ctx context.Context, user uuid.UUID, st *domain.ApprovalStatus) ([]*domain.Approval, error) {
	return v.repo.ListApprovals(ctx, user, st)
}

func (v chatApprovals) RespondApproval(ctx context.Context, id, user uuid.UUID, ok bool, reason string) (*domain.Approval, error) {
	return v.engine.RespondApproval(ctx, id, user, ok, reason)
}

type scheduledJobQueue interface {
	agent.JobQueue
	MarkAgentJobsWaitingForProvider(context.Context) error
}

// agentJobsOp leaves due jobs queued with a visible reason while inference is unavailable.
func agentJobsOp(chat handlers.ChatAgent, queue scheduledJobQueue, engine agent.JobEngine, budget time.Duration) func(context.Context) error {
	ag, ok := chat.(*agent.Agent)
	if !ok || ag == nil || ag.Model == nil {
		return queue.MarkAgentJobsWaitingForProvider
	}
	return (&agent.JobRunner{Queue: queue, Engine: engine, Agent: ag, Budget: budget}).Run
}

var _ handlers.AgentToolRunner = (*agent.Agent)(nil) // the host tools route is served only if this holds
