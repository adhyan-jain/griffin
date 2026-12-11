package api

import (
	"context"
	"fmt"
	"github.com/google/uuid"
	"github.com/griffin/core/internal/domain"
	"github.com/griffin/core/internal/hands/browser"
	"log/slog"
	"net/http"
	"time"

	"github.com/griffin/core/internal/agent"
	"github.com/griffin/core/internal/api/handlers"
	"github.com/griffin/core/internal/api/middleware"
	"github.com/griffin/core/internal/config"
	"github.com/griffin/core/internal/database"
	"github.com/griffin/core/internal/manager"
	"github.com/griffin/core/internal/policy"
	"github.com/griffin/core/internal/repository"
	"github.com/griffin/core/internal/research"
	"github.com/griffin/core/internal/runner"
	"github.com/griffin/core/internal/service"
	"github.com/griffin/core/internal/storage"
)

// Server coordinates HTTP routing, middleware chains, and lifecycle.
type Server struct {
	httpServer *http.Server
	cfg        *config.Config
	logger     *slog.Logger
	engine     *service.TaskEngine
}

// ServerDependencies holds all required repositories and services for HTTP routing.
type ServerDependencies struct {
	Config       *config.Config
	Logger       *slog.Logger
	DB           *database.DB
	Engine       *service.TaskEngine
	TaskRepo     repository.TaskRepository
	ApprovalRepo repository.ApprovalRepository
	AgentRepo    repository.AgentRepository
	// ScheduleRepo enables recurring schedule materialization during scheduler ticks.
	ScheduleRepo repository.ScheduleRepository
	// HostRepo enables the host API (laptop/phone hosts) when set.
	HostRepo repository.HostRepository
	// PolicyRepo stores the owner's permission policy; used with HostRepo.
	PolicyRepo repository.PolicyRepository
	// PermissionMemory tracks decisions and suggests auto-approvals.
	PermissionMemory *policy.Memory
	// PermissionMemoryRepo stores permission memory rows.
	PermissionMemoryRepo policy.MemoryStore
	// DeviceDecider chooses the next screen step for a phone; nil means phone device-use is unavailable.
	DeviceDecider browser.Decider
	// OutreachDrafter writes first drafts for people found by a campaign; nil means drafting is unavailable.
	OutreachDrafter *service.OutreachDrafter
	// OutreachRepo enables campaigns and their people (cold mail, applications); nil leaves the routes off.
	OutreachRepo *repository.OutreachRepository
	// AliasRepo stores the owner's aliases ("mummy" means "mom"); nil leaves aliases off.
	AliasRepo repository.AliasRepository
	// ListingRepo stores internship listings, companies, boards and scan history; nil leaves the listings routes and sync off.
	ListingRepo *repository.OpportunityRepository
	// Assess runs the opportunity assessment routine on a host claim; nil leaves it to the model path.
	Assess *service.OpportunityAssess
	// Prep prepares application packages (the APPLICATION PREP routine and the Prepare application button); nil turns both off.
	Prep *service.ApplicationPrep
	// GitHubLogin is the owner's GitHub username, for the repo hygiene routine on a host claim.
	GitHubLogin string
	// CommunityReplies writes the reply for each new thread of the daily community scan on a host claim; nil leaves those cells empty.
	CommunityReplies service.OutreachChatter
	// Reminders sets reminders from chat and delivers due ones on each notification poll; nil leaves reminders off.
	Reminders *service.Reminders
	// NotificationRepo is the notification outbox devices read from; nil leaves the routes off.
	NotificationRepo repository.NotificationRepository
	// ReportRepo enables the scorecard and per-task audit trail; nil leaves those routes off.
	ReportRepo *repository.ReportRepository
	// TaskQualityRepo enables task quality scoring and scorecard streaming; nil leaves stream off.
	TaskQualityRepo repository.TaskQualityRepository
	// Calls enables the inbound call webhooks (signed by the phone provider, not by the owner); nil leaves them off.
	Calls *handlers.CallsHandler
	// InboundEventRepo persists and reads triaged inbound events.
	InboundEventRepo *repository.InboundEventRepository
	// InboundTriage classifies incoming notifications and alerts.
	InboundTriage *service.InboundTriageService
	// Briefer enables GET /api/v1/brief; nil leaves it off.
	Briefer handlers.BriefBuilder
	// Dsa enables the DSA coach routes; nil leaves them off.
	Dsa *service.DsaCoach
	// MemoryDocs manages the soul/user/memory Markdown triad; nil leaves memory routes off.
	MemoryDocs *service.MemoryDocsService
	// UsageRepo aggregates task_usage telemetry across engines; nil leaves GET /api/v1/usage off.
	UsageRepo repository.UsageRepository
	// ProfileRepo holds the owner's settings (the manager's name).
	ProfileRepo repository.ProfileRepository
	// Agent answers chat with typed tools (and serves Undo); nil leaves chat on the old path.
	Agent handlers.ChatAgent
	// VoiceBrain is the fast model for voice chat; nil means every voice turn hands off to the worker.
	VoiceBrain      handlers.VoiceBrain
	ArtifactRepo    repository.ArtifactRepository
	StorageService  *storage.StorageService
	WorkerDefRepo   repository.WorkerDefinitionRepository
	OrchRepo        repository.OrchestrationRepository
	Orchestrator    *service.JJOrchestrator
	Factory         *service.AgentFactoryService
	ManagerRegistry *manager.Registry
	Wakeup          handlers.RunnerWakeup
	InstanceMgr     runner.InstanceManager
	// TTS provides high-fidelity provider-based neural voice synthesis.
	TTS *service.TTSService
	// InboxRepo persists synchronized email threads and assessments.
	InboxRepo *repository.InboxRepository
	// GmailSyncer handles incremental synchronization and assessment triage.
	GmailSyncer *service.GmailSyncer
	// DiscoveryRepo persists discovered jobs and submission receipts.
	DiscoveryRepo *repository.DiscoveryRepository
	// JobDiscovery runs independent sweeps across authorized ATS endpoints.
	JobDiscovery *service.JobDiscoveryService
	// ProactiveOps run on every scheduler tick (briefs, watchdog, sync, discovery) in API mode.
	ProactiveOps []handlers.ProactiveOp
	// ResearchRepo enables research runs, steps, and evidence; nil leaves the routes off.
	ResearchRepo *repository.ResearchRepository
	// KnowledgeRepo enables canonical entities, relationships, and observations; nil leaves the routes off.
	KnowledgeRepo *repository.KnowledgeRepository
	// PeopleRepo holds the person records the Alumni page reads; nil leaves the alumni routes off.
	PeopleRepo *repository.PeopleRepository
	// OwnerProfileRepo supplies the sender facts in alumni drafts; nil means drafts carry placeholders.
	OwnerProfileRepo *repository.OwnerProfileRepository
	// CampaignRepo enables priority outreach campaigns; nil instantiates default from DB.
	CampaignRepo *repository.CampaignRepository
	// CampaignService provides business logic for the VIT alumni campaign.
	CampaignService *service.VITCampaignService
	// ResearchEngine runs iterative research; nil leaves it off.
	ResearchEngine *research.Engine
	// UserTx opens RLS-enforced per-request transactions. Required in production; when nil outside
	// production, repositories use whatever connection they were built with (tests/dev).
	UserTx *database.UserTxManager
	// Roadblocks enables interactive clarification questions for in-flight tasks.
	Roadblocks *service.Roadblocks
}

// NewServer initializes and configures the HTTP server.
func NewServer(deps ServerDependencies) *Server {
	if deps.Logger == nil {
		deps.Logger = slog.Default()
	}

	if deps.ManagerRegistry == nil {
		deps.ManagerRegistry = manager.NewDefaultRegistry()
	}
	if deps.WorkerDefRepo != nil && deps.Factory == nil {
		deps.Factory = service.NewAgentFactoryService(deps.WorkerDefRepo, deps.ManagerRegistry, deps.Logger)
	}
	if deps.OrchRepo != nil && deps.Orchestrator == nil && deps.Engine != nil && deps.TaskRepo != nil {
		deps.Orchestrator = service.NewJJOrchestrator(deps.Engine, deps.OrchRepo, deps.TaskRepo, deps.ManagerRegistry, deps.Factory, nil, deps.Logger)
	}
	if deps.Agent != nil && deps.Engine != nil {
		deps.Engine.OnPrepareJJTurn(deps.Agent.PrepareJJTurn)
		deps.Engine.OnAgentJobComplete(deps.Agent.CompleteAgentJob)
		deps.Engine.OnAgentJobFail(deps.Agent.FailAgentJob)
	}

	mux := http.NewServeMux()

	// 1. Health & Readiness handlers (unauthenticated)
	healthHandler := handlers.NewHealthHandler(deps.DB)
	mux.HandleFunc("GET /healthz", healthHandler.Healthz)
	mux.HandleFunc("GET /readyz", healthHandler.Readyz)

	// Development-only login. Never registered in production, even if ENABLE_DEV_LOGIN is set
	// (config.Load also refuses that combination).
	if deps.DB != nil && deps.Config != nil && deps.Config.EnableDevLogin && !deps.Config.IsProduction() {
		authHandler := handlers.NewAuthHandler(deps.DB, deps.Config.SupabaseJWTSecret)
		mux.HandleFunc("POST /api/v1/auth/login", authHandler.Login)
	}

	// 2. User-authenticated route groups
	authOpts := middleware.AuthOptions{
		HMACSecret: deps.Config.SupabaseJWTSecret,
		Issuer:     deps.Config.SupabaseJWTIssuer,
	}
	if deps.Config.SupabaseJWKSURL != "" {
		authOpts.JWKS = middleware.NewJWKSCache(deps.Config.SupabaseJWKSURL, nil)
	}
	if deps.Config != nil {
		authOpts.AllowedEmails = deps.Config.AllowedUserEmails
		authOpts.AllowedUserIDs = deps.Config.AllowedUserIDs
		if len(deps.Config.AllowedUserIDs) == 0 {
			deps.Logger.Warn("ALLOWED_USER_IDS not set: operator is identified by email claim only")
		}
	}
	authenticate := middleware.AuthenticateUser(authOpts)
	// User routes: authenticate, then (when configured) run in an RLS-enforced transaction.
	var userScope func(http.Handler) http.Handler
	switch {
	case deps.UserTx != nil:
		userScope = middleware.RLSTransaction(deps.UserTx, deps.Logger)
	case deps.Config != nil && deps.Config.IsProduction():
		userScope = middleware.RLSTransaction(nil, deps.Logger) // fail closed: refuses every request
	default:
		userScope = func(h http.Handler) http.Handler { return h }
	}
	userAuth := func(h http.Handler) http.Handler { return authenticate(userScope(h)) }

	scaleToZero := false
	if deps.Config != nil {
		scaleToZero = deps.Config.ScaleToZeroEnabled
	}

	// Hosts (ADR-074): when a live host can take plain work the cloud runner is not woken for it. The
	// manual Wake button keeps the raw controller: an explicit wake is always honoured.
	rawWakeup := deps.Wakeup
	var hostSvc *service.HostService
	if deps.HostRepo != nil && deps.TaskRepo != nil && deps.Config != nil && deps.Config.HostsEnabled {
		leaseSec := 60
		if deps.Config != nil && deps.Config.LeaseDurationSeconds > 0 {
			leaseSec = deps.Config.LeaseDurationSeconds
		}
		hostSvc = service.NewHostService(deps.HostRepo, deps.TaskRepo, time.Duration(leaseSec)*time.Second, deps.Logger)
		if deps.Wakeup != nil {
			deps.Wakeup = service.NewHostAwareWakeup(deps.Wakeup, hostSvc, deps.Logger)
		}
	}

	taskHandler := handlers.NewTaskHandler(deps.Engine, deps.TaskRepo, deps.Wakeup, scaleToZero)
	inlineAgent, concreteAgent := deps.Agent.(*agent.Agent)
	if deps.Agent != nil && (!concreteAgent || inlineAgent.Model != nil) {
		taskHandler.WithAgent(deps.Agent)
	}
	if deps.Orchestrator != nil {
		taskHandler.WithPlanReconciler(deps.Orchestrator)
		taskHandler.WithObjectives(deps.Orchestrator)
	}
	mux.Handle("POST /api/v1/tasks", userAuth(http.HandlerFunc(taskHandler.CreateTask)))
	mux.Handle("GET /api/v1/tasks", userAuth(http.HandlerFunc(taskHandler.ListTasks)))
	mux.Handle("GET /api/v1/tasks/{id}", userAuth(http.HandlerFunc(taskHandler.GetTask)))
	mux.Handle("POST /api/v1/tasks/{id}/cancel", userAuth(http.HandlerFunc(taskHandler.CancelTask)))
	mux.Handle("POST /api/v1/tasks/{id}/resume", userAuth(http.HandlerFunc(taskHandler.ResumeTask)))
	mux.Handle("DELETE /api/v1/tasks/{id}", userAuth(http.HandlerFunc(taskHandler.DeleteTask)))
	mux.Handle("POST /api/v1/tasks/{id}/archive", userAuth(http.HandlerFunc(taskHandler.ArchiveTask)))
	mux.Handle("POST /api/v1/tasks/{id}/unarchive", userAuth(http.HandlerFunc(taskHandler.UnarchiveTask)))
	mux.Handle("POST /api/v1/tasks/archived/delete", userAuth(http.HandlerFunc(taskHandler.DeleteArchivedTasks)))
	mux.Handle("GET /api/v1/tasks/{id}/events", userAuth(http.HandlerFunc(taskHandler.GetTaskEvents)))
	mux.Handle("GET /api/v1/tasks/{id}/attempts", userAuth(http.HandlerFunc(taskHandler.GetTaskAttempts)))

	workforceHandler := handlers.NewWorkforceHandler(deps.TaskRepo, deps.TaskQualityRepo)
	mux.Handle("GET /api/v1/workforce/board", userAuth(http.HandlerFunc(workforceHandler.GetBoard)))

	if deps.ReportRepo != nil {
		rh := handlers.NewReportHandler(deps.ReportRepo)
		if deps.TaskQualityRepo != nil {
			rh.SetQualityRepo(deps.TaskQualityRepo)
		}
		mux.Handle("GET /api/v1/scorecard", userAuth(http.HandlerFunc(rh.Scorecard)))
		mux.Handle("GET /api/v1/scorecard/stream", userAuth(http.HandlerFunc(rh.StreamScorecard)))
		mux.Handle("GET /api/v1/tasks/{id}/audit", userAuth(http.HandlerFunc(rh.Audit)))
	}

	if deps.Roadblocks != nil {
		rbh := handlers.NewRoadblockHandler(deps.Roadblocks)
		mux.Handle("GET /api/v1/roadblocks", userAuth(http.HandlerFunc(rbh.ListOpen)))
		mux.Handle("POST /api/v1/roadblocks/{id}/respond", userAuth(http.HandlerFunc(rbh.Respond)))
	}

	if deps.Calls != nil {
		if deps.TaskRepo != nil && deps.Calls.Tasks == nil {
			deps.Calls.Tasks = deps.TaskRepo
		}
		// The provider cannot sign in as the owner: each request is verified by its signature, then runs as the system.
		sys := middleware.SystemScope()
		mux.Handle("POST /api/v1/calls/inbound", sys(http.HandlerFunc(deps.Calls.Inbound)))
		mux.Handle("POST /api/v1/calls/screened", sys(http.HandlerFunc(deps.Calls.Screened)))
		mux.Handle("POST /api/v1/calls/outbound/twiml", sys(http.HandlerFunc(deps.Calls.OutboundTwiML)))
		mux.Handle("POST /api/v1/calls/outbound/gather", sys(http.HandlerFunc(deps.Calls.OutboundGather)))
		mux.Handle("POST /api/v1/calls/outbound/followup", sys(http.HandlerFunc(deps.Calls.OutboundFollowup)))
		mux.Handle("POST /api/v1/calls/outbound", userAuth(http.HandlerFunc(deps.Calls.MakeOutboundCallHTTP)))
		mux.Handle("POST /api/v1/calls/record", userAuth(http.HandlerFunc(deps.Calls.RecordCallHTTP)))
	}
	if deps.Briefer != nil {
		mux.Handle("GET /api/v1/brief", userAuth(handlers.BriefHandler(deps.Briefer)))
		if source, ok := deps.Briefer.(interface {
			MorningShadowOperations() *repository.OperationRepository
		}); ok && source.MorningShadowOperations() != nil {
			mux.Handle("GET /api/v1/brief/shadow", userAuth(handlers.MorningShadowHandler(source.MorningShadowOperations())))
		}
	}
	if deps.InboundEventRepo != nil || deps.InboundTriage != nil {
		inboundHandler := handlers.NewInboundEventHandler(deps.InboundTriage, deps.InboundEventRepo)
		mux.Handle("POST /api/v1/events/inbound", userAuth(http.HandlerFunc(inboundHandler.Ingest)))
		mux.Handle("GET /api/v1/events/inbound", userAuth(http.HandlerFunc(inboundHandler.List)))
	}
	if deps.Dsa != nil {
		dh := handlers.NewDsaHandler(deps.Dsa)
		mux.Handle("GET /api/v1/dsa", userAuth(http.HandlerFunc(dh.Get)))
		mux.Handle("PUT /api/v1/dsa/settings", userAuth(http.HandlerFunc(dh.PutSettings)))
		mux.Handle("POST /api/v1/dsa/sync", userAuth(http.HandlerFunc(dh.Sync)))
		mux.Handle("POST /api/v1/dsa/{slug}/solved", userAuth(http.HandlerFunc(dh.MarkSolved)))
	}
	if deps.MemoryDocs != nil {
		mh := handlers.NewMemoryDocsHandler(deps.MemoryDocs)
		mux.Handle("GET /api/v1/memory/{kind}", userAuth(http.HandlerFunc(mh.Get)))
		mux.Handle("PUT /api/v1/memory/{kind}", userAuth(http.HandlerFunc(mh.Put)))
		mux.Handle("GET /api/v1/memory/{kind}/versions", userAuth(http.HandlerFunc(mh.ListVersions)))
		mux.Handle("GET /api/v1/memory/{kind}/versions/{v}", userAuth(http.HandlerFunc(mh.GetVersion)))
	}
	if deps.UsageRepo != nil {
		uh := handlers.NewUsageHandler(deps.UsageRepo)
		mux.Handle("GET /api/v1/usage", userAuth(http.HandlerFunc(uh.GetUsage)))
	}

	approvalHandler := handlers.NewApprovalHandler(deps.Engine, deps.ApprovalRepo, deps.Wakeup)
	if deps.VoiceBrain != nil {
		approvalHandler = approvalHandler.WithBrain(deps.VoiceBrain)
	}
	mux.Handle("GET /api/v1/approvals", userAuth(http.HandlerFunc(approvalHandler.ListApprovals)))
	mux.Handle("GET /api/v1/approvals/count", userAuth(http.HandlerFunc(approvalHandler.CountApprovals)))
	mux.Handle("POST /api/v1/approvals/{id}/respond", userAuth(http.HandlerFunc(approvalHandler.RespondApproval)))
	mux.Handle("PATCH /api/v1/approvals/{id}", userAuth(http.HandlerFunc(approvalHandler.EditApproval)))
	mux.Handle("POST /api/v1/approvals/{id}/chat", userAuth(http.HandlerFunc(approvalHandler.ReviseApproval)))
	mux.Handle("POST /api/v1/approvals/{id}/revise", userAuth(http.HandlerFunc(approvalHandler.ReviseApproval)))
	mux.Handle("POST /api/v1/approvals/batch", userAuth(http.HandlerFunc(approvalHandler.BatchRespondApprovals)))
	mux.Handle("POST /api/v1/approvals/batch-revise", userAuth(http.HandlerFunc(approvalHandler.BatchReviseApprovals)))

	agentHandler := handlers.NewAgentHandler(deps.AgentRepo)
	mux.Handle("GET /api/v1/agents", userAuth(http.HandlerFunc(agentHandler.ListAgents)))
	mux.Handle("POST /api/v1/agents", userAuth(http.HandlerFunc(agentHandler.RegisterAgent)))

	artifactHandler := handlers.NewArtifactHandler(deps.ArtifactRepo, deps.StorageService, deps.TaskRepo, deps.Config.MaxUploadBytes).
		WithPresignExpiry(time.Duration(deps.Config.S3PresignExpiryMinutes) * time.Minute)
	mux.Handle("GET /api/v1/artifacts", userAuth(http.HandlerFunc(artifactHandler.ListArtifacts)))
	mux.Handle("GET /api/v1/artifacts/{id}", userAuth(http.HandlerFunc(artifactHandler.GetArtifact)))
	mux.Handle("POST /api/v1/artifacts", userAuth(http.HandlerFunc(artifactHandler.CreateArtifact)))
	mux.Handle("POST /api/v1/artifacts/upload", userAuth(http.HandlerFunc(artifactHandler.UploadArtifact)))
	mux.Handle("GET /api/v1/artifacts/{id}/download", userAuth(http.HandlerFunc(artifactHandler.DownloadArtifact)))
	mux.Handle("GET /api/v1/artifacts/{id}/presign", userAuth(http.HandlerFunc(artifactHandler.PresignArtifact)))
	mux.Handle("DELETE /api/v1/artifacts/{id}", userAuth(http.HandlerFunc(artifactHandler.DeleteArtifact)))
	mux.Handle("PUT /api/v1/artifacts/{id}/text", userAuth(http.HandlerFunc(artifactHandler.UpdateArtifactText)))
	mux.Handle("POST /api/v1/lists", userAuth(http.HandlerFunc(artifactHandler.CreateList)))

	// JJ Orchestrator & Manager routes
	if deps.Orchestrator != nil && deps.ManagerRegistry != nil {
		orchHandler := handlers.NewOrchestratorHandler(deps.Orchestrator, deps.ManagerRegistry, deps.Wakeup, scaleToZero)
		mux.Handle("POST /api/v1/orchestrator/requests", userAuth(http.HandlerFunc(orchHandler.SubmitRequest)))
		mux.Handle("GET /api/v1/orchestrator/requests/{id}", userAuth(http.HandlerFunc(orchHandler.GetRequest)))
		mux.Handle("GET /api/v1/orchestrator/plans/{id}", userAuth(http.HandlerFunc(orchHandler.GetPlan)))
		mux.Handle("GET /api/v1/managers", userAuth(http.HandlerFunc(orchHandler.ListManagers)))
		mux.Handle("GET /api/v1/managers/{id}", userAuth(http.HandlerFunc(orchHandler.GetManager)))
	}

	// JJ chat: conversations become one chat task; objectives go through the orchestrator.
	var objectives handlers.ObjectiveSubmitter
	if deps.Orchestrator != nil {
		objectives = deps.Orchestrator
	}
	var profiles handlers.ProfileStore
	if deps.ProfileRepo != nil {
		profiles = deps.ProfileRepo
	}
	var voiceCmds *service.VoiceCommands
	if deps.Engine != nil && deps.ApprovalRepo != nil {
		voiceCmds = &service.VoiceCommands{
			Tasks:     deps.Engine,
			Approvals: voiceApprovals{deps.ApprovalRepo, deps.Engine},
			Secret:    []byte(deps.Config.SupabaseJWTSecret),
			Aliases:   deps.AliasRepo,
		}
		if deps.Calls != nil { // a nil *CallsHandler in the interface would pass the nil check and panic
			voiceCmds.Caller = deps.Calls
		}
	}

	var selfCmds *service.SelfCommands
	if deps.Engine != nil && deps.ApprovalRepo != nil {
		selfCmds = &service.SelfCommands{
			Tasks:     deps.Engine,
			Approvals: voiceApprovals{deps.ApprovalRepo, deps.Engine},
			Audit:     deps.Engine.RecordOwnerCommand,
		}
		if deps.ScheduleRepo != nil {
			selfCmds.Routines = deps.ScheduleRepo
		}
	}

	jjChatHandler := handlers.NewJJChatHandler(deps.Engine, objectives, deps.Wakeup, scaleToZero).
		WithProfiles(profiles).
		WithThreads(deps.Engine).
		WithBrain(deps.VoiceBrain)
	if deps.Reminders != nil {
		jjChatHandler.WithReminders(deps.Reminders)
	}
	if voiceCmds != nil {
		jjChatHandler.WithCommands(voiceCmds)
	}
	if selfCmds != nil {
		jjChatHandler.WithSelfCommands(selfCmds)
	}
	if hostSvc != nil {
		jjChatHandler.WithDeviceCheck(hostSvc.CanCover)
		jjChatHandler.WithPhoneTarget(hostSvc.LaunchTarget)
	}
	if deps.Agent != nil {
		jjChatHandler.WithAgent(deps.Agent)
		mux.Handle("POST /api/v1/jj/undo/{action_id}", userAuth(http.HandlerFunc(handlers.AgentUndoHandler{Agent: deps.Agent}.Undo)))
	}
	if deps.DB != nil {
		var histDB database.Querier = deps.DB.Pool
		if deps.UserTx != nil || (deps.Config != nil && deps.Config.IsProduction()) {
			histDB = database.NewScoped(deps.DB.Pool) // resolves to the request's RLS tx; denied otherwise
		}
		jjHistory := handlers.JJHistoryHandler{Store: agent.NewPGStore(histDB)}
		mux.Handle("GET /api/v1/jj/conversations", userAuth(http.HandlerFunc(jjHistory.ListConversations)))
		mux.Handle("GET /api/v1/jj/conversations/{id}/turns", userAuth(http.HandlerFunc(jjHistory.ConversationTurns)))
	}
	mux.Handle("POST /api/v1/jj/messages", userAuth(http.HandlerFunc(jjChatHandler.PostMessage)))
	mux.Handle("POST /api/v1/tasks/{id}/follow-ups", userAuth(http.HandlerFunc(jjChatHandler.PostFollowUp)))
	if profiles != nil {
		settingsHandler := handlers.NewSettingsHandler(profiles)
		mux.Handle("GET /api/v1/settings/manager-name", userAuth(http.HandlerFunc(settingsHandler.GetManagerName)))
		mux.Handle("PUT /api/v1/settings/manager-name", userAuth(http.HandlerFunc(settingsHandler.PutManagerName)))
		mux.Handle("GET /api/v1/settings/calls", userAuth(http.HandlerFunc(settingsHandler.GetCallSettings)))
		mux.Handle("PUT /api/v1/settings/calls", userAuth(http.HandlerFunc(settingsHandler.PutCallSettings)))
	}
	spokenHandler := handlers.NewSpokenHandler(deps.Engine, &service.Summarizer{Brain: summaryBrain(deps.VoiceBrain)}, profiles)
	mux.Handle("GET /api/v1/tasks/{id}/spoken-summary", userAuth(http.HandlerFunc(spokenHandler.Get)))
	var vaultHandler *handlers.VaultHandler
	if deps.StorageService != nil && deps.ProfileRepo != nil {
		vaultHandler = handlers.NewVaultHandler(deps.StorageService, deps.ProfileRepo, deps.Config.MaxUploadBytes)
		mux.Handle("GET /api/v1/vault", userAuth(http.HandlerFunc(vaultHandler.List)))
		mux.Handle("POST /api/v1/vault", userAuth(http.HandlerFunc(vaultHandler.Add)))
		mux.Handle("GET /api/v1/vault/misses", userAuth(http.HandlerFunc(vaultHandler.ListMisses)))
		mux.Handle("POST /api/v1/vault/misses", userAuth(http.HandlerFunc(vaultHandler.AddMiss)))
		mux.Handle("DELETE /api/v1/vault/misses/{id}", userAuth(http.HandlerFunc(vaultHandler.ResolveMiss)))
	}
	// A nil client is fine here: its Enabled reports false, so every voice turn hands off.
	voiceHandler := handlers.NewVoiceHandler(deps.VoiceBrain, profiles)
	if voiceCmds != nil {
		voiceHandler.WithCommands(voiceCmds)
	}
	mux.Handle("POST /api/v1/voice/turn", userAuth(http.HandlerFunc(voiceHandler.PostTurn)))

	// Neural Voice Synthesis & Auditioning (JARVIS voice layer)
	if deps.TTS != nil {
		ttsHandler := handlers.NewTTSHandler(deps.TTS)
		mux.Handle("GET /api/v1/voice/synthesize", userAuth(http.HandlerFunc(ttsHandler.Synthesize)))
		mux.Handle("GET /api/v1/voice/voices", userAuth(http.HandlerFunc(ttsHandler.Voices)))
	}

	// Inbox Intelligence & Recruiter Assessment Sync
	if deps.GmailSyncer != nil || deps.InboxRepo != nil {
		inboxHandler := handlers.NewInboxHandler(deps.GmailSyncer, deps.InboxRepo)
		mux.Handle("POST /api/v1/inbox/sync", userAuth(http.HandlerFunc(inboxHandler.Sync)))
		mux.Handle("GET /api/v1/inbox/sync-state", userAuth(http.HandlerFunc(inboxHandler.SyncState)))
		mux.Handle("GET /api/v1/inbox/assessments", userAuth(http.HandlerFunc(inboxHandler.Assessments)))
	}

	// Independent Job Discovery & Opportunity Staging
	if deps.JobDiscovery != nil || deps.DiscoveryRepo != nil {
		discHandler := handlers.NewDiscoveryHandler(deps.JobDiscovery, deps.DiscoveryRepo)
		mux.Handle("POST /api/v1/discovery/run", userAuth(http.HandlerFunc(discHandler.Run)))
		mux.Handle("GET /api/v1/discovery/jobs", userAuth(http.HandlerFunc(discHandler.Jobs)))
	}

	// Worker Definition / Agent Factory routes
	if deps.Factory != nil {
		workerDefHandler := handlers.NewWorkerDefinitionHandler(deps.Factory)
		mux.Handle("GET /api/v1/workers/definitions", userAuth(http.HandlerFunc(workerDefHandler.ListDefinitions)))
		mux.Handle("GET /api/v1/workers/definitions/{id}", userAuth(http.HandlerFunc(workerDefHandler.GetDefinition)))
		mux.Handle("GET /api/v1/workers/definitions/{id}/versions", userAuth(http.HandlerFunc(workerDefHandler.GetDefinitionVersions)))
		mux.Handle("POST /api/v1/workers/definitions", userAuth(http.HandlerFunc(workerDefHandler.CreateDefinition)))
		mux.Handle("PUT /api/v1/workers/definitions/{id}", userAuth(http.HandlerFunc(workerDefHandler.UpdateDefinition)))
		mux.Handle("POST /api/v1/workers/definitions/{id}/toggle", userAuth(http.HandlerFunc(workerDefHandler.ToggleDefinition)))
	}

	// 3. Worker-authenticated route group & Scheduler route
	authenticateWorker := middleware.AuthenticateWorker(deps.Config.WorkerAPIKey)
	// Worker-key routes are the explicit system path (cross-tenant claim/heartbeat/tick).
	workerAuth := func(h http.Handler) http.Handler { return authenticateWorker(middleware.SystemScope()(h)) }
	workerHandler := handlers.NewWorkerHandler(deps.Engine, time.Duration(deps.Config.LeaseDurationSeconds)*time.Second)

	mux.Handle("POST /api/v1/workers/claim", workerAuth(http.HandlerFunc(workerHandler.ClaimTask)))
	mux.Handle("POST /api/v1/workers/{task_id}/heartbeat", workerAuth(http.HandlerFunc(workerHandler.Heartbeat)))
	mux.Handle("POST /api/v1/workers/{task_id}/complete", workerAuth(http.HandlerFunc(workerHandler.CompleteTask)))
	mux.Handle("POST /api/v1/workers/{task_id}/fail", workerAuth(http.HandlerFunc(workerHandler.FailTask)))
	mux.Handle("POST /api/v1/workers/tasks/{id}/events", workerAuth(http.HandlerFunc(handlers.NewTaskEventsHandler(deps.TaskRepo).IngestWorkerEvents)))
	if tr, ok := deps.Agent.(handlers.AgentToolRunner); ok && deps.Engine != nil {
		ha := handlers.HostAgentHandler{Tools: tr, Tasks: deps.Engine}
		mux.Handle("GET /api/v1/workers/agent/tools", workerAuth(http.HandlerFunc(ha.WorkerListTools)))
		mux.Handle("POST /api/v1/workers/agent/tools/{name}", workerAuth(http.HandlerFunc(ha.WorkerCallTool)))
	}

	schedulerHandler := handlers.NewSchedulerHandler(deps.Engine, deps.TaskRepo, deps.ScheduleRepo, deps.Wakeup, deps.Logger).WithProactive(deps.ProactiveOps...)
	mux.Handle("POST /api/v1/scheduler/tick", workerAuth(http.HandlerFunc(schedulerHandler.Tick)))
	// The same tick, from an EventBridge rule that invokes the Lambda directly (the Web Adapter posts the event to
	// /events). It needs no API key and no IAM role; API Gateway traffic is refused by EventBridgeOnly.
	mux.Handle("POST /events", handlers.EventBridgeOnly(middleware.SystemScope()(http.HandlerFunc(schedulerHandler.Tick))))

	// Execution hosts (laptop, phone). Owner routes use the user JWT; host routes use a per-host token and
	// never touch the database directly.
	if hostSvc != nil {
		var policySvc *service.PolicyService
		if deps.PolicyRepo != nil {
			policySvc = service.NewPolicyService(deps.PolicyRepo)
		}
		hostHandler := handlers.NewHostHandler(hostSvc, deps.Engine, policySvc)
		if archiver, ok := deps.TaskRepo.(repository.TaskArchiver); ok {
			hostHandler.WithAutoArchive(&service.AutoArchiver{Store: archiver})
		}
		if deps.StorageService != nil {
			var research service.ResearchRunner
			if deps.ResearchEngine != nil {
				research = deps.ResearchEngine
			}
			lists := service.NewCodeLists(service.CodeListsDeps{Store: deps.StorageService, Tasks: deps.TaskRepo, Engine: deps.Engine, Logger: deps.Logger,
				GitHubLogin: deps.GitHubLogin, CommunityReplies: deps.CommunityReplies, Listings: deps.ListingRepo, Assess: deps.Assess,
				Prep: deps.Prep, Reminders: deps.Reminders, Research: research, People: deps.PeopleRepo})
			hostHandler.WithTrackerLists(lists)
		}
		mux.Handle("POST /api/v1/hosts", userAuth(http.HandlerFunc(hostHandler.RegisterHost)))
		mux.Handle("GET /api/v1/hosts", userAuth(http.HandlerFunc(hostHandler.ListHosts)))
		mux.Handle("PATCH /api/v1/hosts/{id}", userAuth(http.HandlerFunc(hostHandler.UpdateHost)))
		mux.Handle("DELETE /api/v1/hosts/{id}", userAuth(http.HandlerFunc(hostHandler.RevokeHost)))

		if deps.ListingRepo != nil {
			listingHandler := handlers.NewListingsHandler(deps.ListingRepo).WithPackages(deps.ListingRepo)
			mux.Handle("GET /api/v1/listings", userAuth(http.HandlerFunc(listingHandler.List)))
			mux.Handle("POST /api/v1/listings/{id}/close", userAuth(http.HandlerFunc(listingHandler.Close)))
			var preparer handlers.PackagePreparer
			if deps.Prep != nil {
				preparer = deps.Prep
			}
			packagesHandler := handlers.NewPackagesHandler(preparer, deps.ListingRepo)
			if deps.TaskRepo != nil {
				packagesHandler.WithApply(deps.ListingRepo, deps.TaskRepo, deps.Wakeup)
			}
			mux.Handle("POST /api/v1/listings/{id}/prepare", userAuth(http.HandlerFunc(packagesHandler.Prepare)))
			mux.Handle("POST /api/v1/listings/{id}/apply", userAuth(http.HandlerFunc(packagesHandler.Apply)))
			mux.Handle("GET /api/v1/listings/{id}/package", userAuth(http.HandlerFunc(packagesHandler.ForListing)))
			mux.Handle("GET /api/v1/packages/{id}", userAuth(http.HandlerFunc(packagesHandler.Get)))
			sourcesHandler := handlers.NewSourcesHandler(deps.ListingRepo)
			mux.Handle("GET /api/v1/sources/health", userAuth(http.HandlerFunc(sourcesHandler.Health)))
		}

		if deps.NotificationRepo != nil {
			notifHandler := handlers.NewNotificationsHandler(deps.NotificationRepo)
			if deps.Reminders != nil {
				notifHandler.WithReminders(deps.Reminders)
			}
			mux.Handle("GET /api/v1/notifications", userAuth(http.HandlerFunc(notifHandler.List)))
			mux.Handle("POST /api/v1/notifications/ack", userAuth(http.HandlerFunc(notifHandler.Ack)))
		}

		if deps.AliasRepo != nil {
			aliasHandler := handlers.NewAliasesHandler(deps.AliasRepo)
			mux.Handle("GET /api/v1/aliases", userAuth(http.HandlerFunc(aliasHandler.List)))
			mux.Handle("PUT /api/v1/aliases", userAuth(http.HandlerFunc(aliasHandler.Put)))
			mux.Handle("DELETE /api/v1/aliases/{alias}", userAuth(http.HandlerFunc(aliasHandler.Delete)))
		}

		if policySvc != nil {
			permHandler := handlers.NewPermissionsHandler(policySvc, deps.PermissionMemory)
			mux.Handle("GET /api/v1/permissions", userAuth(http.HandlerFunc(permHandler.Get)))
			mux.Handle("PUT /api/v1/permissions", userAuth(http.HandlerFunc(permHandler.Put)))
			mux.Handle("GET /api/v1/permissions/suggestions", userAuth(http.HandlerFunc(permHandler.ListSuggestions)))
			mux.Handle("POST /api/v1/permissions/suggestions/accept", userAuth(http.HandlerFunc(permHandler.AcceptSuggestion)))
			mux.Handle("POST /api/v1/permissions/suggestions/dismiss", userAuth(http.HandlerFunc(permHandler.DismissSuggestion)))
			mux.Handle("GET /api/v1/host/policy", middleware.AuthenticateHost(hostSvc)(http.HandlerFunc(permHandler.HostGet)))
		}

		hostAuth := middleware.AuthenticateHost(hostSvc)
		if vaultHandler != nil { // a host with the files capability can mirror documents and answer misses
			mux.Handle("GET /api/v1/host/vault", hostAuth(http.HandlerFunc(vaultHandler.List)))
			mux.Handle("POST /api/v1/host/vault", hostAuth(http.HandlerFunc(vaultHandler.Add)))
			mux.Handle("GET /api/v1/host/vault/misses", hostAuth(http.HandlerFunc(vaultHandler.ListMisses)))
			mux.Handle("DELETE /api/v1/host/vault/misses/{id}", hostAuth(http.HandlerFunc(vaultHandler.ResolveMiss)))
			mux.Handle("GET /api/v1/host/artifacts/{id}", hostAuth(http.HandlerFunc(artifactHandler.GetArtifact)))
			mux.Handle("GET /api/v1/host/artifacts/{id}/download", hostAuth(http.HandlerFunc(artifactHandler.DownloadArtifact)))
			mux.Handle("GET /api/v1/host/artifacts/{id}/presign", hostAuth(http.HandlerFunc(artifactHandler.PresignArtifact)))
		}
		if deps.DeviceDecider != nil {
			mux.Handle("POST /api/v1/host/device/next", hostAuth(http.HandlerFunc(handlers.NewDeviceHandler(deps.DeviceDecider).Next)))
		}
		// The agent's typed tools for a host's model tasks (read by cmd/griffin-mcp); only for a task the host holds.
		if tr, ok := deps.Agent.(handlers.AgentToolRunner); ok && deps.Engine != nil {
			ha := handlers.HostAgentHandler{Tools: tr, Tasks: deps.Engine}
			mux.Handle("GET /api/v1/host/agent/tools", hostAuth(http.HandlerFunc(ha.ListTools)))
			mux.Handle("POST /api/v1/host/agent/tools/{name}", hostAuth(http.HandlerFunc(ha.CallTool)))
		}
		mux.Handle("POST /api/v1/host/heartbeat", hostAuth(http.HandlerFunc(hostHandler.Heartbeat)))
		mux.Handle("POST /api/v1/host/claim", hostAuth(http.HandlerFunc(hostHandler.Claim)))
		mux.Handle("POST /api/v1/host/tasks/{task_id}/heartbeat", hostAuth(http.HandlerFunc(hostHandler.TaskHeartbeat)))
		mux.Handle("POST /api/v1/host/tasks/{task_id}/approval", hostAuth(http.HandlerFunc(hostHandler.RequestApproval)))
		mux.Handle("POST /api/v1/host/tasks/{task_id}/complete", hostAuth(http.HandlerFunc(hostHandler.CompleteTask)))
		mux.Handle("POST /api/v1/host/tasks/{task_id}/fail", hostAuth(http.HandlerFunc(hostHandler.FailTask)))
		mux.Handle("POST /api/v1/host/tasks/{id}/events", hostAuth(http.HandlerFunc(handlers.NewTaskEventsHandler(deps.TaskRepo).IngestHostEvents)))
		if deps.InboundEventRepo != nil || deps.InboundTriage != nil {
			inboundHandler := handlers.NewInboundEventHandler(deps.InboundTriage, deps.InboundEventRepo)
			mux.Handle("POST /api/v1/host/events/inbound", hostAuth(http.HandlerFunc(inboundHandler.Ingest)))
		}
	}

	// Outreach: campaigns and the people in them. Owner routes use the sign-in; a host's routes (below, inside the
	// host block) can add people, draft, claim the next send within the limits and report results, but never approve.
	if deps.OutreachRepo != nil {
		oh := handlers.NewOutreachHandler(deps.OutreachRepo, deps.OutreachDrafter)
		mux.Handle("POST /api/v1/outreach/campaigns", userAuth(http.HandlerFunc(oh.CreateCampaign)))
		mux.Handle("GET /api/v1/outreach/campaigns", userAuth(http.HandlerFunc(oh.ListCampaigns)))
		mux.Handle("PATCH /api/v1/outreach/campaigns/{id}", userAuth(http.HandlerFunc(oh.UpdateCampaign)))
		mux.Handle("GET /api/v1/outreach/campaigns/{id}/targets", userAuth(http.HandlerFunc(oh.ListTargets)))
		mux.Handle("POST /api/v1/outreach/campaigns/{id}/targets", userAuth(http.HandlerFunc(oh.AddTargets)))
		mux.Handle("POST /api/v1/outreach/campaigns/{id}/draft", userAuth(http.HandlerFunc(oh.Draft)))
		mux.Handle("POST /api/v1/outreach/campaigns/{id}/next", userAuth(http.HandlerFunc(oh.Next)))
		mux.Handle("GET /api/v1/outreach/campaigns/{id}/export.csv", userAuth(http.HandlerFunc(oh.Export)))
		mux.Handle("PATCH /api/v1/outreach/targets/{id}", userAuth(http.HandlerFunc(oh.UpdateTarget)))
		mux.Handle("POST /api/v1/outreach/replies", userAuth(http.HandlerFunc(oh.Reply)))
		mux.Handle("GET /api/v1/outreach/awaiting", userAuth(http.HandlerFunc(oh.Awaiting)))
		if hostSvc != nil {
			ha := middleware.AuthenticateHost(hostSvc)
			mux.Handle("GET /api/v1/host/outreach/campaigns", ha(http.HandlerFunc(oh.ListCampaigns)))
			mux.Handle("GET /api/v1/host/outreach/campaigns/{id}/targets", ha(http.HandlerFunc(oh.ListTargets)))
			mux.Handle("POST /api/v1/host/outreach/campaigns/{id}/targets", ha(http.HandlerFunc(oh.AddTargets)))
			mux.Handle("POST /api/v1/host/outreach/campaigns/{id}/next", ha(http.HandlerFunc(oh.Next)))
			mux.Handle("PATCH /api/v1/host/outreach/targets/{id}", ha(http.HandlerFunc(oh.UpdateTarget)))
			mux.Handle("POST /api/v1/host/outreach/replies", ha(http.HandlerFunc(oh.Reply)))
			mux.Handle("GET /api/v1/host/outreach/awaiting", ha(http.HandlerFunc(oh.Awaiting)))
		}
	}

	// Research Engine & Knowledge Graph routes
	if deps.ResearchRepo != nil && deps.ResearchEngine != nil {
		rh := handlers.NewResearchHandler(deps.ResearchEngine, deps.ResearchRepo)
		if deps.Engine != nil {
			// A run is advanced by a task a worker or host claims, never by work left running after the response.
			rh.WithScheduler(func(ctx context.Context, t *domain.Task) error {
				_, err := deps.Engine.CreateTask(ctx, t, nil)
				return err
			})
		}
		mux.Handle("POST /api/v1/research", userAuth(http.HandlerFunc(rh.Create)))
		mux.Handle("GET /api/v1/research", userAuth(http.HandlerFunc(rh.List)))
		mux.Handle("GET /api/v1/research/{id}", userAuth(http.HandlerFunc(rh.Get)))
		mux.Handle("POST /api/v1/research/{id}/pause", userAuth(http.HandlerFunc(rh.Pause)))
		mux.Handle("POST /api/v1/research/{id}/resume", userAuth(http.HandlerFunc(rh.Resume)))
		mux.Handle("POST /api/v1/research/{id}/cancel", userAuth(http.HandlerFunc(rh.Cancel)))
		mux.Handle("GET /api/v1/research/{id}/evidence", userAuth(http.HandlerFunc(rh.Evidence)))
	}

	if deps.ListingRepo != nil {
		ch := handlers.NewCompaniesHandler(deps.ListingRepo)
		mux.Handle("GET /api/v1/companies", userAuth(http.HandlerFunc(ch.List)))
		mux.Handle("GET /api/v1/companies/explorer", userAuth(http.HandlerFunc(ch.List)))
		mux.Handle("GET /api/v1/companies/{id}", userAuth(http.HandlerFunc(ch.Get)))
	}

	if deps.PeopleRepo != nil {
		var importer handlers.AlumniImporter
		if deps.StorageService != nil {
			importer = &service.AlumniPeople{Lists: deps.StorageService, People: deps.PeopleRepo}
		}
		var holder handlers.OutreachHolder
		if deps.Engine != nil {
			holder = deps.Engine
		}
		ah := handlers.NewAlumniHandler(deps.PeopleRepo, importer, holder, deps.Config.AlumniGraduationCutoff)
		// Drafts take the sender's facts from the structured profile, else from the Library profile document.
		var profiles service.OwnerProfileWithLibrary
		if deps.OwnerProfileRepo != nil {
			profiles.Structured = deps.OwnerProfileRepo
		}
		if deps.StorageService != nil {
			profiles.Library = (&service.TrackerLists{Store: deps.StorageService}).ProfileText
		}
		ah.Profiles = profiles
		mux.Handle("GET /api/v1/alumni", userAuth(http.HandlerFunc(ah.List)))
		mux.Handle("GET /api/v1/alumni/explorer", userAuth(http.HandlerFunc(ah.List)))
		mux.Handle("POST /api/v1/alumni/import", userAuth(http.HandlerFunc(ah.Import)))
		mux.Handle("PATCH /api/v1/alumni/{id}", userAuth(http.HandlerFunc(ah.Update)))
		mux.Handle("PATCH /api/v1/alumni/{id}/verification", userAuth(http.HandlerFunc(ah.Verify)))
		mux.Handle("POST /api/v1/alumni/{id}/outreach", userAuth(http.HandlerFunc(ah.Outreach)))
		mux.Handle("GET /api/v1/alumni/{id}/draft", userAuth(http.HandlerFunc(ah.GenerateDraft)))

		var campSvc = deps.CampaignService
		if campSvc == nil && deps.DB != nil {
			var campDB database.Querier = deps.DB.Pool
			if deps.UserTx != nil || (deps.Config != nil && deps.Config.IsProduction()) {
				campDB = database.NewScoped(deps.DB.Pool) // resolves to the request's RLS tx; denied otherwise
			}
			campRepo := deps.CampaignRepo
			if campRepo == nil {
				campRepo = repository.NewCampaignRepository(campDB)
			}
			campSvc = service.NewVITCampaignService(campDB, deps.PeopleRepo, campRepo)
		}
		if campSvc != nil {
			campSvc.SetOwnerProfiles(profiles)
			ch := handlers.NewCampaignHandler(campSvc)
			mux.Handle("GET /api/v1/campaigns/vit-alumni/stats", userAuth(http.HandlerFunc(ch.GetStats)))
			mux.Handle("GET /api/v1/campaigns/vit-alumni/queue", userAuth(http.HandlerFunc(ch.GetQueue)))
			mux.Handle("POST /api/v1/campaigns/vit-alumni/build-queue", userAuth(http.HandlerFunc(ch.BuildQueue)))
			mux.Handle("PATCH /api/v1/campaigns/vit-alumni/targets/{id}", userAuth(http.HandlerFunc(ch.UpdateTargetAction)))
			mux.Handle("GET /api/v1/alumni/search-query", userAuth(http.HandlerFunc(ch.GetLinkedInSearchQueries)))
			mux.Handle("POST /api/v1/alumni/search-query", userAuth(http.HandlerFunc(ch.GetLinkedInSearchQueries)))
		}
	}

	// Runner management endpoints
	runnerHandler := handlers.NewRunnerHandler(deps.InstanceMgr, rawWakeup, scaleToZero)
	mux.Handle("GET /api/v1/runner/status", userAuth(http.HandlerFunc(runnerHandler.GetStatus)))
	mux.Handle("POST /api/v1/runner/wake", userAuth(http.HandlerFunc(runnerHandler.WakeRunner)))
	// System status: evidence-derived component health for the authenticated user.
	var statusDB handlers.DBPinger
	var statusStore handlers.SystemStatusStore
	if deps.DB != nil {
		statusDB = deps.DB
		var q database.Querier = deps.DB.Pool
		if deps.UserTx != nil || (deps.Config != nil && deps.Config.IsProduction()) {
			q = database.NewScoped(deps.DB.Pool) // resolves to the request's RLS tx; denied otherwise
		}
		statusStore = handlers.NewPostgresSystemStatusStore(q)
	}
	var statusStorage handlers.StorageProber
	statusBucket := ""
	if deps.StorageService != nil && deps.StorageService.Provider() != nil {
		statusStorage = deps.StorageService.Provider()
		statusBucket = deps.StorageService.Bucket()
	}
	registeredTools := -1
	if a, ok := deps.Agent.(*agent.Agent); ok && a != nil && a.Registry != nil {
		registeredTools = len(a.Registry.Names())
	}
	var systemHandler *handlers.SystemHandler
	if registeredTools < 0 {
		systemHandler = handlers.NewSystemHandler(statusDB, statusStore, statusStorage, statusBucket, deps.InstanceMgr, scaleToZero)
	} else {
		systemHandler = handlers.NewSystemHandler(statusDB, statusStore, statusStorage, statusBucket, deps.InstanceMgr, scaleToZero, registeredTools)
	}
	mux.Handle("GET /api/v1/system/status", userAuth(http.HandlerFunc(systemHandler.GetStatus)))

	// Capability readiness: which proactive integrations are wired in this process. Booleans only,
	// no configuration values, so a missing integration is reported instead of looking live.
	mux.Handle("GET /api/v1/system/capabilities", userAuth(handlers.CapabilitiesHandler(map[string]bool{
		"inbox":           deps.GmailSyncer != nil && deps.InboxRepo != nil,
		"inbound_events":  deps.InboundTriage != nil && deps.InboundEventRepo != nil,
		"job_discovery":   deps.JobDiscovery != nil && deps.DiscoveryRepo != nil,
		"neural_voice":    deps.TTS != nil,
		"briefing":        deps.Briefer != nil,
		"calls":           deps.Calls != nil,
		"hosts":           deps.HostRepo != nil,
		"push_configured": deps.Config != nil && deps.Config.NtfyTopic != "",
		"research":        deps.ResearchEngine != nil && deps.ResearchRepo != nil,
		"knowledge":       deps.KnowledgeRepo != nil,
	})))

	// Stopping the shared runner affects every tenant, so it is operator-only: worker key (constant-time
	// compare in AuthenticateWorker), never a user JWT. The browser must not hold this key.
	mux.Handle("POST /api/v1/runner/sleep", workerAuth(http.HandlerFunc(runnerHandler.SleepRunner)))

	// 4. Global middleware wrapping with CORS
	// Cap JSON bodies at 1 MiB; artifact routes enforce MaxUploadBytes themselves.
	handler := middleware.CORS(deps.Config.CORSAllowedOrigins)(
		middleware.BodyLimit(middleware.DefaultMaxBodyBytes, middleware.IsArtifactUploadRoute)(
			middleware.RequestID(
				middleware.Logger(deps.Logger)(
					middleware.Recovery(deps.Logger)(mux),
				),
			),
		),
	)

	addr := fmt.Sprintf(":%d", deps.Config.Port)
	srv := &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	return &Server{
		httpServer: srv,
		cfg:        deps.Config,
		logger:     deps.Logger,
		engine:     deps.Engine,
	}
}

// Handler returns the underlying http.Handler for testing.
func (s *Server) Handler() http.Handler {
	return s.httpServer.Handler
}

// Start begins listening and serving traffic.
func (s *Server) Start() error {
	s.logger.Info("Starting Griffin HTTP Server", "addr", s.httpServer.Addr, "env", s.cfg.Environment)
	if err := s.httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		return fmt.Errorf("http server failure: %w", err)
	}
	return nil
}

// Shutdown gracefully drains active connections.
func (s *Server) Shutdown(ctx context.Context) error {
	s.logger.Info("Gracefully shutting down HTTP server")
	return s.httpServer.Shutdown(ctx)
}

// summaryBrain adapts the fast voice model for summaries; nil stays nil so summaries fall back to the answer's own sentences.
func summaryBrain(b handlers.VoiceBrain) service.PlanBrain {
	if b == nil {
		return nil
	}
	if pb, ok := b.(service.PlanBrain); ok {
		return pb
	}
	return nil
}

// voiceApprovals joins the approval list (a repository) and the decision (the engine) for the voice commands.
type voiceApprovals struct {
	repo   repository.ApprovalRepository
	engine *service.TaskEngine
}

func (v voiceApprovals) ListApprovals(ctx context.Context, user uuid.UUID, st *domain.ApprovalStatus) ([]*domain.Approval, error) {
	return v.repo.ListApprovals(ctx, user, st)
}

func (v voiceApprovals) RespondApproval(ctx context.Context, id, user uuid.UUID, ok bool, reason string) (*domain.Approval, error) {
	return v.engine.RespondApproval(ctx, id, user, ok, reason)
}
