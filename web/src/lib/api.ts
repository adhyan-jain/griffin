/**
 * Griffin API client. Types mirror the Go backend (internal/domain) exactly, so pages consume
 * server payloads directly with no adapter layer.
 */

import { getSupabase, getSupabaseAccessToken } from "@/lib/supabase";

// Production builds must set NEXT_PUBLIC_API_URL; the localhost fallback exists for `next dev` only.
const API_BASE_URL =
  process.env.NEXT_PUBLIC_API_URL ||
  (process.env.NODE_ENV === "production" ? "" : "http://localhost:8080");

/**
 * Development-only login (POST /api/v1/auth/login). The flag is inlined at build time and is
 * absent from production builds, so the dev login UI and call path are dead code there. The
 * backend additionally refuses to register that route in production.
 */
export const DEV_LOGIN_ENABLED = process.env.NEXT_PUBLIC_ENABLE_DEV_LOGIN === "true";

// ---------------------------------------------------------------------------
// Domain types (backend wire format)
// ---------------------------------------------------------------------------

export type TaskStatus =
  | "CREATED"
  | "ROUTED"
  | "QUEUED"
  | "RUNNING"
  | "WAITING_FOR_DEPENDENCY"
  | "VERIFYING"
  | "AWAITING_APPROVAL"
  | "RETRYING"
  | "COMPLETED"
  | "FAILED"
  | "CANCELLED";

export type TaskPriority = "CRITICAL_P0" | "HIGH_P1" | "NORMAL_P2" | "BACKGROUND_P3";

export type RiskTier = "safe" | "reversible" | "outward";

export interface PermissionSuggestion {
  key: string;
  class: string;
  times_approved: number;
  consecutive_unedited_approvals: number;
  suggestion_state: "suggested";
  notes?: string;
}

export interface Roadblock {
  id: string;
  task_id: string;
  question: string;
  options: string[];
  allows_custom_input: boolean;
  default_option?: string | null;
  status: "open" | "answered" | "expired" | "cancelled";
  expires_at: string;
  created_at: string;
}

export interface BoardCard {
  task_id: string;
  title: string;
  manager: string;
  status: string;
  leased_by?: string | null;
  lease_expires_at?: string | null;
  current_step?: string | null;
  started_at?: string | null;
  risk: RiskTier;
  quality?: { score: number; verdict: "OK" | "DEGRADED_NEEDS_REVIEW" };
}

export interface TaskQuality {
  task_id: string;
  user_id: string;
  seq: number;
  score: number;
  verdict: "OK" | "DEGRADED_NEEDS_REVIEW";
  reasons: string[];
  scorer: string;
  created_at: string;
}

export interface WorkforceBoard {
  columns: {
    queued: BoardCard[];
    running: BoardCard[];
    waiting: BoardCard[];
    done_today: BoardCard[];
    failed: BoardCard[];
  };
}

export interface EngineUsage {
  engine: string;
  turns: number;
  input_tokens: number;
  output_tokens: number;
  duration_ms: number;
  vram_peak_mb?: number | null;
  energy_j?: number | null;
  flops_est?: number | null;
  cost_usd: number;
}

export interface UsageReport {
  days: number;
  by_engine: EngineUsage[];
  totals: EngineUsage;
}

export interface MorningShadowItem {
  id: string;
  text: string;
  recorded_at?: string | null;
  due_at?: string | null;
}

export interface MorningShadowSection {
  name: string;
  state: string;
  coverage: string;
  unavailable_reason?: string;
  observed_at?: string | null;
  last_verified_at?: string | null;
  items: MorningShadowItem[];
}

export interface MorningShadow {
  as_of: string;
  outcome: string;
  sections: MorningShadowSection[];
}

export interface MorningShadowRun {
  run_key: string;
  status: string;
  result?: MorningShadow;
  last_error?: string;
  updated_at: string;
}

export interface MorningShadowStatus {
  available: boolean;
  latest: MorningShadowRun | null;
  history: MorningShadowRun[];
}

export interface MemoryDoc {
  kind: "soul" | "user" | "memory";
  content: string;
  version: number;
  updated_at: string;
}

export interface MemoryDocVersion {
  kind: "soul" | "user" | "memory";
  version: number;
  content: string;
  edited_by: "owner" | "jj" | "seed";
  s3_key?: string | null;
  created_at: string;
}

export const PRIORITIES: { value: TaskPriority; label: string }[] = [
  { value: "CRITICAL_P0", label: "Critical" },
  { value: "HIGH_P1", label: "High" },
  { value: "NORMAL_P2", label: "Normal" },
  { value: "BACKGROUND_P3", label: "Low" },
];

export interface Task {
  id: string;
  user_id: string;
  workspace_id?: string | null;
  parent_id?: string | null;
  root_id?: string | null;
  manager_domain: string;
  title: string;
  goal: string;
  input_payload?: unknown;
  output_payload?: unknown;
  status: TaskStatus;
  priority: TaskPriority;
  risk?: RiskTier;
  /** The worker (or "JJ_ORCHESTRATOR" for a coordinating parent) holding the task's lease. */
  leased_by?: string | null;
  retry_count: number;
  max_retries: number;
  outcome?: "verified" | "confirmed_empty" | "partial" | "blocked" | "failed" | "externally_unknown" | null;
  waiting_reason?: string | null;
  deadline_at?: string | null;
  failure_reason?: string | null;
  scheduled_for?: string | null;
  started_at?: string | null;
  completed_at?: string | null;
  created_at: string;
  updated_at: string;
}

export interface TaskAttempt {
  id: string;
  task_id: string;
  worker_id: string;
  attempt_number: number;
  status: string;
  planned_provider?: string | null;
  actual_provider?: string | null;
  model?: string | null;
  exit_code?: number | null;
  termination_reason?: string | null;
  fallback_reason?: string | null;
  fallback_stage?: string | null;
  usage?: unknown;
  prompt_tokens: number;
  completion_tokens: number;
  duration_ms: number;
  error_message?: string | null;
  started_at: string;
  completed_at?: string | null;
}

export type TaskEventKind =
  | "stdout"
  | "stderr"
  | "tool_call"
  | "tool_result"
  | "step_start"
  | "step_end"
  | "note";

export interface TaskEvent {
  id: number;
  seq?: number;
  task_id: string;
  event_type?: string;
  kind?: TaskEventKind;
  message?: string;
  metadata?: unknown;
  payload?: Record<string, unknown>;
  created_at: string;
}

export interface TaskEventStreamResponse {
  events: TaskEvent[];
  next: number;
  before?: number;
  has_more?: boolean;
}

export type ApprovalStatus = "PENDING" | "APPROVED" | "REJECTED" | "EXPIRED";

export interface Approval {
  id: string;
  task_id: string;
  action_type: string;
  risk_level: "LOW" | "MEDIUM" | "HIGH" | "CRITICAL";
  summary: string;
  action_payload?: unknown;
  status: ApprovalStatus;
  decision_reason?: string | null;
  decided_at?: string | null;
  expires_at?: string | null;
  created_at: string;
}

export interface AttachmentMeta {
  name: string;
  content_type: string;
  sha256?: string;
  size: number;
  url?: string;
}

export type OutreachStatus = "found" | "drafted" | "approved" | "sent" | "replied" | "followup_due" | "closed";

export interface OutreachLimits {
  daily_cap: number;
  min_gap_seconds: number;
  jitter_seconds: number;
  quiet_start_hour: number;
  quiet_end_hour: number;
  followup_after_day: number;
  max_followups: number;
}

export interface OutreachCampaign {
  id: string;
  name: string;
  goal: string;
  channel: "email" | "linkedin" | "whatsapp" | "instagram" | "other";
  status: "active" | "paused" | "done";
  limits: OutreachLimits;
  counts: Partial<Record<OutreachStatus, number>>;
  created_at: string;
}

export interface OutreachTarget {
  id: string;
  campaign_id: string;
  name: string;
  handle: string;
  info?: string;
  status: OutreachStatus;
  draft?: string;
  sent_at?: string | null;
  replied_at?: string | null;
  reply_text?: string;
  next_followup_at?: string | null;
  followups_sent: number;
  notes?: string;
  updated_at: string;
}

export interface Artifact {
  id: string;
  task_id?: string | null;
  title: string;
  artifact_type: string;
  storage_provider: string;
  filename?: string | null;
  file_size_bytes?: number | null;
  mime_type?: string | null;
  /** Free-form tags; `{ kind: "list" }` marks a living list. */
  metadata?: { kind?: string; tracker?: string } | null;
  updated_at?: string;
  created_at: string;
}

export interface Manager {
  id: string;
  name: string;
  description: string;
  domain: string;
  responsibilities: string[];
  supported_task_types: string[];
  allowed_capabilities: string[];
  available_workers: string[];
}

export interface RunnerStatus {
  scale_to_zero_enabled: boolean;
  state: "running" | "stopped" | "stopping" | "pending" | "unknown";
  timestamp: string;
}

export interface Orchestration {
  id: string;
  root_task_id: string;
  request_text: string;
  manager_id: string;
  status: string;
  final_response?: string | null;
  created_at: string;
}

/** internal/domain.ChildTaskPlan */
export interface ChildTaskPlan {
  key: string;
  title: string;
  goal?: string;
  manager_domain: string;
  worker_key?: string;
  priority?: TaskPriority;
  capabilities_required?: string[] | null;
  approval_required: boolean;
  action_type?: string;
  risk_level?: Approval["risk_level"];
}

/** internal/domain.PlanDependency: task_key waits for depends_on_key. */
export interface PlanDependency {
  task_key: string;
  depends_on_key: string;
}

/** internal/domain.PlanPayload */
export interface PlanPayload {
  objective?: string;
  interpreted_request?: string;
  manager_id?: string;
  task_type?: string;
  priority?: TaskPriority;
  child_tasks: ChildTaskPlan[] | null;
  dependencies?: PlanDependency[] | null;
  expected_outputs?: string[] | null;
  verification_criteria?: string[] | null;
}

export interface OrchestrationPlan {
  id: string;
  orchestration_id?: string;
  objective: string;
  manager_id: string;
  status: string;
  plan_payload: PlanPayload;
}

export type ComponentState = "ok" | "degraded" | "down" | "unknown";
export const SYSTEM_COMPONENTS = ["api", "database", "worker", "provider", "scheduler", "storage", "runner", "devices", "tools", "coding", "connectors"] as const;
export type SystemComponentName = (typeof SYSTEM_COMPONENTS)[number];

export interface ComponentStatus {
  state: ComponentState;
  evidence: string;
  observed_at: string | null;
}

/** GET /api/v1/system/status */
export interface SystemStatus {
  generated_at: string;
  components: Partial<Record<SystemComponentName, ComponentStatus>>;
}

export interface SubmitResult {
  orchestration: Orchestration;
  plan: OrchestrationPlan;
}

/** runner.wake from POST /api/v1/jj/messages. */
export interface RunnerWake {
  wake: "signaled" | "skipped" | "failed" | "disabled";
  detail?: string;
}

export type VaultCategory = "id" | "finance" | "resume" | "certificate" | "other";

export interface VaultEntry {
  id: string;
  label: string;
  category: VaultCategory;
  sensitive: boolean;
  encrypted: boolean;
  filename?: string;
  size_bytes: number;
  source?: string;
  fingerprint?: string;
  created_at: string;
}

export interface VaultMiss {
  id: string;
  query: string;
  task_id?: string;
  count: number;
  at: string;
}

export interface ManagerNameSetting {
  manager_name: string;
  default: string;
  is_default: boolean;
}

export interface VoiceTurnResult {
  kind: "wake" | "conversation" | "objective" | "command";
  reply: string;
  handoff: boolean;
  manager_name: string;
  fallback?: string;
  confirm_token?: string;
}

export interface ImageData {
  mime_type: string;
  data: string; // base64
}

export interface JJHistoryTurn {
  role: "user" | "assistant";
  text: string;
  images?: ImageData[];
}

export interface JJMessageRequest {
  message: string;
  conversation_id?: string;
  history?: JJHistoryTurn[];
  priority?: TaskPriority;
  idempotency_key?: string;
  /** Force a fresh task even if the message looks like a continuation. */
  new_task?: boolean;
  /** Continue that finished task (the owner's choice, overriding the guess). */
  continue_task_id?: string;
  images?: ImageData[];
}

/** Set when the message was added to an earlier task's thread instead of becoming a new task. */
export interface JJContinued {
  task_id: string;
  root_id: string;
  title: string;
  /** Why it was judged a continuation, in words the owner can read. */
  reason: string;
}

/** Set when the message became a new task but might continue an earlier one. */
export interface JJSuggestion {
  task_id: string;
  title: string;
  reason: string;
}

export interface DeviceNote {
  capabilities: string[];
  message: string;
}

/** One thing JJ did during an agent turn. `pending`: waiting in Approvals. `undo_id`: reversible once. */
export interface JJAction {
  tool: string;
  effect?: "read" | "internal" | "external" | RiskTier;
  summary: string;
  undo_id?: string;
  pending?: boolean;
}

/** One row of GET /api/v1/jj/conversations. */
export interface JJConversationSummary {
  id: string;
  updated_at: string;
  preview: string;
}

/** One stored message from GET /api/v1/jj/conversations/{id}/turns. */
export interface JJStoredTurn {
  role: "user" | "assistant";
  text: string;
  idempotency_key?: string;
  actions: JJAction[];
  created_at: string;
}

/** 201 body of POST /api/v1/jj/messages. */
export type JJMessageResult = (
  | { kind: "conversation"; conversation_id: string; task_id: string; runner?: RunnerWake }
  | { kind: "conversation"; conversation_id: string; task_id?: undefined; response: string; actions?: JJAction[]; runner?: RunnerWake }
  | { kind: "objective"; conversation_id: string; orchestration: Orchestration; plan: OrchestrationPlan; runner?: RunnerWake; needs_device?: DeviceNote }
) & { continued?: JJContinued; suggestion?: JJSuggestion };

// ---------------------------------------------------------------------------
// Devices (hosts): a laptop or phone that connects out and does work (ADR-074, ADR-077)
// ---------------------------------------------------------------------------

export type HostKind = "laptop" | "phone";
export type HostMode = "laptop" | "phone" | "none";
export type HostCapability = "agent" | "browser" | "files" | "shell" | "phone_apps" | "sms" | "calls" | "messaging" | "web" | "desktop" | "phone_ui" | "jj_brain";

export interface HostView {
  id: string;
  name: string;
  kind: HostKind;
  /** Granted by you. */
  capabilities: HostCapability[];
  /** What the device reported it can do at its last contact. */
  advertised: HostCapability[];
  /** Granted AND reported: what it may actually do. */
  effective_capabilities: HostCapability[];
  version: string;
  paused: boolean;
  live: boolean;
  last_seen_at?: string | null;
  created_at: string;
}

export interface WaitingTask {
  id: string;
  title: string;
  requires: HostCapability[];
  /** True when a live device can take it now. */
  covered: boolean;
}

export interface HostOverview {
  mode: HostMode;
  hosts: HostView[];
  waiting: WaitingTask[];
}

export interface RegisteredHost {
  host: HostView;
  /** Shown once. Only its hash is kept. */
  token: string;
}

// ---------------------------------------------------------------------------
// Permissions: what your devices may do (PRD 7.16, ADR-079)
// ---------------------------------------------------------------------------

export type PolicyMode = "off" | "ask" | "auto";
export type ActionClass = "read" | "draft" | "send" | "submit" | "buy" | "delete" | "call";

export interface PolicyRule {
  device?: "laptop" | "phone";
  capability?: HostCapability;
  app?: string;
  folder?: string;
  contact?: string;
  class?: ActionClass;
  mode: PolicyMode;
}

export interface Policy {
  default: PolicyMode;
  rules: PolicyRule[];
  /** While in the future, Full mode is on (laptop folder limits lifted). */
  full_until?: string | null;
}

export interface PolicyView {
  policy: Policy;
  /** 0 means nothing saved yet: the safe default applies. */
  version: number;
}

export interface UserProfile {
  id: string;
  email: string;
  role: string;
}

// ---------------------------------------------------------------------------
// Research Engine, Company Intelligence & Alumni Knowledge Graph
// ---------------------------------------------------------------------------

export type ResearchDepth = "quick" | "standard" | "deep" | "comprehensive";

export type ResearchPhase =
  | "REQUEST_RECEIVED"
  | "CONTEXT_LOADING"
  | "OBJECTIVE_ANALYSIS"
  | "RESEARCH_PLANNING"
  | "SOURCE_DISCOVERY"
  | "INFORMATION_RETRIEVAL"
  | "CONTENT_INSPECTION"
  | "EXTRACTION"
  | "EVIDENCE_VALIDATION"
  | "GAP_ANALYSIS"
  | "FOLLOW_UP_RESEARCH"
  | "SYNTHESIS"
  | "PERSISTENCE"
  | "COMPLETED"
  | "PAUSED"
  | "CANCELLED"
  | "FAILED";

export interface ResearchFinding {
  id: string;
  topic: string;
  claim: string;
  extracted_value?: string;
  quote: string;
  evidence_id?: string;
  source_url?: string;
  confidence: number;
  is_contradiction?: boolean;
  status: EvidenceStatus;
  question_id?: string;
  subject?: string;
  property?: string;
}

export type EvidenceStatus =
  | "discovered"
  | "inspected"
  | "supported"
  | "cross_verified"
  | "conflicting"
  | "outdated"
  | "unverified"
  | "rejected";

export type ResearchPlaybook = "generic" | "internship_watch" | "company_intelligence" | "alumni_intelligence";

export interface ResearchRequest {
  playbook?: ResearchPlaybook;
  objective: string;
  context?: Record<string, unknown>;
  constraints?: string[];
  research_questions?: string[];
  source_preferences?: string[];
  source_exclusions?: string[];
  depth: ResearchDepth;
  max_searches?: number;
  max_pages?: number;
  max_model_calls?: number;
  max_time_seconds?: number;
}

export interface ResearchQuestion {
  id: string;
  question: string;
  category?: string;
  status: string;
  answer?: string;
  supporting_evidence_ids?: string[];
  finding_ids?: string[];
}

export interface ResearchPlan {
  questions: ResearchQuestion[];
  initial_queries: string[];
  target_source_types?: string[];
  estimated_rounds?: number;
}

export interface ResearchRun {
  id: string;
  user_id: string;
  playbook: string;
  objective: string;
  depth: ResearchDepth;
  status: ResearchPhase;
  plan?: ResearchPlan;
  context_data?: Record<string, unknown>;
  constraints_list?: string[];
  budget_config?: Record<string, number>;
  progress_metrics?: Record<string, number>;
  findings?: ResearchFinding[];
  unresolved_questions?: string[];
  report_markdown?: string;
  report_structured?: Record<string, unknown>;
  error_message?: string;
  round: number;
  pending_queries?: string[];
  executed_queries?: string[];
  pending_urls?: string[];
  seen_urls?: string[];
  stop_reason: string;
  next_step_index?: number;
  revision?: number;
  completed_at?: string | null;
  created_at: string;
  updated_at: string;
}

export interface EvidenceItem {
  id: string;
  user_id: string;
  run_id?: string | null;
  source_id?: string | null;
  entity_id?: string | null;
  claim: string;
  extracted_value?: string;
  excerpt_quote: string;
  source_url: string;
  source_domain: string;
  source_type?: string;
  publication_date?: string | null;
  retrieved_at: string;
  verified_at?: string | null;
  reliability?: string;
  confidence: number;
  status: EvidenceStatus;
  extraction_method?: string;
  model_used?: string;
  created_at: string;
}

/** Who a company observation's claim comes from (domain.OriginCompanyReported / OriginIndependent / OriginUnknown). */
export type ClaimOrigin = "company_reported" | "independent" | "unknown";

/** One dated, sourced value of one company property (domain.CompanyObservation). */
export interface CompanyObservation {
  id?: string;
  company_id?: string;
  property: string;
  value: string;
  source_url: string;
  claim_origin: ClaimOrigin | string;
  evidence_id: string | null;
  observed_at: string;
  age_days: number;
}

/** GET /companies row (repository.CompanySummary). `domain` is omitted by the server when unknown. */
export interface CompanyCard {
  id: string;
  name: string;
  normalized_name: string;
  domain?: string | null;
  kind: string;
  status: string;
  discovered_via: string;
  evidence_url?: string | null;
  created_at: string;
  updated_at: string;
  open_listings: number;
  latest_observations: CompanyObservation[];
}

export interface CompanyListing {
  id: string;
  role: string;
  stage: string;
  location: string;
  pay: string;
  url: string;
  official_url: string | null;
  source_kind: string;
  verification: string;
  open: boolean;
  last_seen_at: string | null;
}

export interface CompanyEvidence {
  id: string;
  claim: string;
  value: string;
  quote: string;
  source_url: string;
  status: string;
  confidence: number;
  retrieved_at: string;
}

/** GET /companies/{id} (repository.CompanyDetail). */
export interface CompanyDetail {
  company: Omit<CompanyCard, "open_listings" | "latest_observations">;
  open_listings: number;
  listings: CompanyListing[];
  observations: CompanyObservation[];
  evidence: CompanyEvidence[];
}

export type ContactState = "not_contacted" | "drafted" | "approved" | "sent_manually" | "replied" | "opted_out";
export type RoleFamily = "tech" | "operations";
export type OutreachChannel = "linkedin" | "email" | "other";

/** GET /alumni row (domain.Person plus the server's meets_cutoff). */
export interface AlumniCard {
  id: string;
  name: string;
  profile_url: string | null;
  company: string;
  title: string;
  club?: string;
  country?: string;
  graduation_year: number | null;
  graduation_year_evidence_id: string | null;
  /** "tracker_batch" (from the tracker's batch cell), "evidence", or absent. */
  graduation_year_source?: string;
  role_family?: string;
  role_family_inferred: boolean;
  do_not_contact: boolean;
  contact_state: ContactState;
  last_verified_at: string | null;
  /** True only for a known year at or before the server's cutoff. */
  meets_cutoff: boolean;
  campus?: string;
  vit_affiliation?: string;
  branch?: string;
  degree?: string;
  graduation_date?: string | null;
  graduation_eligibility?: "eligible" | "borderline_2022" | "ineligible" | "unknown";
  acm_vit_affiliation?: "confirmed" | "likely" | "unknown" | "not_confirmed";
  acm_role?: string;
  acm_tenure?: string;
  acm_source?: string;
  acm_evidence_excerpt?: string;
  normalized_title?: string;
  professional_function?: string;
  seniority?: string;
  priority_tier?: "P1" | "P2" | "P3" | "P4" | "REVIEW";
  priority_score?: number;
  priority_rationale?: string;
  metadata: Record<string, unknown> | null;
}

/** PATCH /alumni/{id}/verification body: every claim carries its evidence (source URL and excerpt). */
export interface AlumniVerification {
  campus?: { value: "vellore" | "chennai" | "ap" | "bhopal" | "other"; source_url: string; excerpt: string };
  graduation?: { year: number; date?: string; source_url: string; excerpt: string };
  acm?: { status: "confirmed" | "likely" | "not_confirmed"; role?: string; tenure?: string; source_url: string; excerpt: string };
  contact_route?: { value: string; source_url: string };
}

export interface AlumniFilters {
  grad_year_max?: number;
  role_family?: RoleFamily;
  company?: string;
  country?: string;
  campus?: string;
  acm_vit_affiliation?: string;
  priority_tier?: string;
  seniority?: string;
  graduation_eligibility?: string;
  professional_function?: string;
  contactability_status?: string;
  min_classification_confidence?: number;
  search?: string;
  sort_by_priority?: boolean;
  do_not_contact?: boolean;
  limit?: number;
}

export interface AlumniImportResult {
  created: number;
  updated: number;
  skipped: number;
}

export interface VITCampaignStats {
  total_people: number;
  confirmed_vellore: number;
  eligible_cohort: number;
  borderline_2022: number;
  confirmed_acm: number;
  likely_acm: number;
  tech_roles: number;
  ops_roles: number;
  with_pay_evidence: number;
  publicly_contactable: number;
  unverified: number;
  do_not_contact_count: number;
  tier_p1_count: number;
  tier_p2_count: number;
  tier_p3_count: number;
  tier_p4_count: number;
  tier_review_count: number;
  drafts_ready: number;
  needs_user_review: number;
  approved: number;
  messages_sent_manually: number;
  replies_received: number;
  last_refreshed_at: string;
}

export interface VITQueueBuild {
  considered: number;
  queued: number;
  needs_user_review: number;
  skipped_do_not_contact: number;
  skipped_excluded_employer: number;
  skipped_unverified: number;
  skipped_no_profile_url: number;
  stats: VITCampaignStats;
}

export interface VITCampaignTarget {
  id: string;
  campaign_id: string;
  person_id: string;
  name: string;
  profile_url: string;
  company: string;
  title: string;
  campus: string;
  graduation_year?: number;
  graduation_eligibility: string;
  acm_vit_affiliation: string;
  acm_role?: string;
  priority_tier: string;
  priority_score: number;
  priority_rationale?: string;
  pay_potential: string;
  funding_stage?: string;
  industry?: string;
  extended_status: string;
  short_note?: string;
  alternative_draft?: string;
  selection_reason?: string;
  personalisation_evidence?: Record<string, unknown>;
  do_not_contact: boolean;
  sent_at?: string | null;
  replied_at?: string | null;
  created_at: string;
  updated_at: string;
}

export interface LinkedInSearchQuery {
  category: string;
  query: string;
  target_audience: string;
  url: string;
  instructions: string;
}

export interface DraftProposal {
  short_note: string;
  warm_draft: string;
  selection_reason: string;
  verified_facts: string[];
  excluded_facts: string[];
  preferred_route: string;
  contact_handle: string;
}

// ---------------------------------------------------------------------------
// Auth/token plumbing
// ---------------------------------------------------------------------------

const TOKEN_KEY = "griffin_auth_token";
const USER_KEY = "griffin_user_profile";

export function getAuthToken(): string | null {
  // Only the dev-login token lives in localStorage, and only when dev login is enabled.
  if (!DEV_LOGIN_ENABLED || typeof window === "undefined") return null;
  return localStorage.getItem(TOKEN_KEY);
}

/** Resolves the bearer token: Supabase session first, then (dev builds only) the dev token. */
export async function resolveAuthToken(): Promise<string | null> {
  return (await getSupabaseAccessToken()) ?? getAuthToken();
}

export function setAuthToken(token: string, user: UserProfile): void {
  if (!DEV_LOGIN_ENABLED || typeof window === "undefined") return;
  localStorage.setItem(TOKEN_KEY, token);
  localStorage.setItem(USER_KEY, JSON.stringify(user));
}

/** Caches the signed-in profile for display (never a credential). */
export function setCurrentUser(user: UserProfile): void {
  if (typeof window === "undefined") return;
  localStorage.setItem(USER_KEY, JSON.stringify(user));
}

export function clearAuthToken(): void {
  if (typeof window === "undefined") return;
  localStorage.removeItem(TOKEN_KEY);
  localStorage.removeItem(USER_KEY);
  void getSupabase()?.auth.signOut();
}

export function getCurrentUser(): UserProfile | null {
  if (typeof window === "undefined") return null;
  try {
    const raw = localStorage.getItem(USER_KEY);
    return raw ? (JSON.parse(raw) as UserProfile) : null;
  } catch {
    return null;
  }
}

/** An HTTP error from the API; `status` lets callers tell "not found" from "broken". */
export class ApiError extends Error {
  constructor(
    message: string,
    readonly status: number,
  ) {
    super(message);
    this.name = "ApiError";
  }
}

/** POST /api/v1/jj/messages answered 404: the backend that serves it is not deployed yet. */
export class JJEndpointUnavailable extends Error {
  constructor() {
    super("The JJ messages endpoint is not available on this backend.");
    this.name = "JJEndpointUnavailable";
  }
}

async function errorMessage(res: Response): Promise<string> {
  let message = `HTTP ${res.status}: ${res.statusText}`;
  try {
    const body = await res.json();
    const detail = body?.error;
    if (typeof detail === "string") message = detail;
    else if (detail?.message) message = detail.message;
    else if (body?.message) message = body.message;
  } catch {
    // keep status text
  }
  return message;
}

async function unwrap<T>(res: Response): Promise<T> {
  if (res.status === 204) return {} as T;
  // The API wraps payloads as { success, data }; unwrap so callers receive the data itself.
  const body = await res.json();
  if (body && typeof body === "object" && "success" in body && "data" in body) {
    return body.data as T;
  }
  return body as T;
}

/** Optional per-call options; pass a signal so an obsolete request can be cancelled. */
export interface ReqOpts {
  signal?: AbortSignal;
}

async function doFetch<T>(path: string, options: RequestInit): Promise<T> {
  const token = await resolveAuthToken();
  const headers = new Headers(options.headers || {});
  if (token) headers.set("Authorization", `Bearer ${token}`);
  if (!headers.has("Content-Type") && !(options.body instanceof FormData)) {
    headers.set("Content-Type", "application/json");
  }
  const res = await fetch(`${API_BASE_URL}${path}`, { ...options, headers });
  if (!res.ok) throw new ApiError(await errorMessage(res), res.status);
  return unwrap<T>(res);
}

interface SharedGet {
  promise: Promise<unknown>;
  controller: AbortController;
  refs: number;
}
const inflightGets = new Map<string, SharedGet>();

const abortError = () => new DOMException("The request was aborted", "AbortError");

/**
 * GETs for the same URL that overlap in time share ONE network request. It is reference-counted:
 * the underlying request is aborted only once every caller has aborted. Nothing is cached after
 * the request settles, and writes are never shared.
 */
async function fetchWithAuth<T>(path: string, options: RequestInit = {}): Promise<T> {
  const method = (options.method ?? "GET").toUpperCase();
  if (method !== "GET") return doFetch<T>(path, options);

  const { signal, ...rest } = options;
  if (signal?.aborted) throw abortError();

  let shared = inflightGets.get(path);
  if (!shared) {
    const controller = new AbortController();
    const created: SharedGet = { controller, refs: 0, promise: Promise.resolve() };
    created.promise = doFetch<unknown>(path, { ...rest, signal: controller.signal }).finally(() => {
      if (inflightGets.get(path) === created) inflightGets.delete(path);
    });
    inflightGets.set(path, created);
    shared = created;
  }
  const entry = shared;
  entry.refs += 1;

  return new Promise<T>((resolve, reject) => {
    let settled = false;
    const onAbort = () => {
      if (settled) return;
      settled = true;
      entry.refs -= 1;
      if (entry.refs <= 0) {
        entry.controller.abort();
        // Never let a later caller join a request we just aborted: React runs a stopped poller's
        // cleanup and the next effect in one synchronous commit, so the entry must leave the map now.
        if (inflightGets.get(path) === entry) inflightGets.delete(path);
      }
      reject(abortError());
    };
    signal?.addEventListener("abort", onAbort, { once: true });
    entry.promise.then(
      (value) => {
        if (settled) return;
        settled = true;
        signal?.removeEventListener("abort", onAbort);
        resolve(value as T);
      },
      (err) => {
        if (settled) return;
        settled = true;
        signal?.removeEventListener("abort", onAbort);
        reject(err);
      },
    );
  });
}

/** Lists come back as `null` when empty on some endpoints; always hand pages an array. */
async function fetchList<T>(path: string, opts?: ReqOpts): Promise<T[]> {
  return (await fetchWithAuth<T[] | null>(path, opts)) ?? [];
}

// ---------------------------------------------------------------------------
// Client
// ---------------------------------------------------------------------------

/** One verified internship: read by code from a site's own listing, never written by a model. */
export type Listing = {
  id: string;
  source: string;
  company: string;
  role: string;
  url: string;
  location: string;
  pay: string;
  tier: string;
  stage: "verified" | "drafted" | "approved" | "submitting" | "confirmed" | "needs_you" | "closed";
  stage_note: string;
  posted_at?: string | null;
  last_checked_at?: string | null;
  created_at: string;
  /** "employer_ats" and "employer_site" are the employer's own posting; "aggregator" is a third-party lead. */
  source_kind?: "employer_ats" | "employer_site" | "aggregator";
  /** Only an employer's own posting, fetched by code, is employer_verified; everything else is a lead. */
  verification?: "lead" | "employer_verified";
  /** What Griffin concluded from the listing's text; null until it has been assessed. */
  assessment?: ListingAssessment | null;
  /** The listing's application package in brief; null when none was prepared. */
  package?: PackageBrief | null;
};

export type PackageStatus = "draft" | "needs_owner" | "ready_for_approval" | "approved" | "rejected";

export type PackageBrief = {
  id: string;
  status: PackageStatus;
  /** The approval that decides this package; set once it is waiting on the approvals page. */
  approval_id: string | null;
  missing_count: number;
};

/** One of the owner's projects chosen for a posting, with the exact posting words that matched. */
export type PackageProject = {
  project: string;
  facts: { id?: string; text: string }[];
  skills: string[];
  quote: string;
};

export type PackageAnswer = { question: string; answer: string; source: string; quote?: string };

export type PackageDocument = { name: string; status: "ready" | "written" | "missing"; note?: string; quote?: string };

/** Everything prepared for one application. Nothing in it has been sent. */
export type ApplicationPackage = {
  id: string;
  listing_id: string;
  resume_file: string;
  role_class: string;
  selected_projects: PackageProject[];
  cover_letter: string;
  answers: PackageAnswer[];
  required_documents: PackageDocument[];
  deadline: string | null;
  missing_information: string[];
  evidence: { reason: string; quote: string }[];
  status: PackageStatus;
  approval_id: string | null;
  model_used?: string | null;
  model_calls: number;
  created_at: string;
  updated_at: string;
};

export type ValueClass = "exceptional" | "strong" | "good" | "exploratory" | "low";
export type Eligibility = "confirmed" | "likely" | "unknown" | "ineligible";

/** One part of the value score. `unknown` parts were not in the listing and sit at the midpoint of their range. */
export type ValueComponent = { name: string; max: number; points: number; reason: string; quote?: string; unknown: boolean };

export type ListingAssessment = {
  employment_class: "internship" | "full_time" | "unknown";
  role_class: string;
  eligibility: Eligibility;
  /** Why, with the exact words of the posting; a reason without a quote is an observation by code. */
  eligibility_reasons: { reason: string; quote: string }[];
  location_fit: "india" | "remote_ok" | "relocation" | "outside" | "unknown";
  grad_year_fit: "fit" | "mismatch" | "unknown";
  /** Monthly rupees stated by the listing (0 when it says unpaid); null when it says nothing. */
  compensation_monthly_inr: number | null;
  compensation_quote?: string;
  duration: string | null;
  skills_matched: { skill: string; quote: string }[];
  value_score: number;
  value_breakdown: ValueComponent[];
  value_class: ValueClass;
  assessed_at: string;
  model_used?: string | null;
};

export const api = {
  /** Supabase email/password sign-in (the production path). */
  async signIn(email: string, password: string): Promise<UserProfile> {
    const sb = getSupabase();
    if (!sb) throw new Error("Supabase is not configured (NEXT_PUBLIC_SUPABASE_URL / _ANON_KEY).");
    const { data, error } = await sb.auth.signInWithPassword({ email, password });
    if (error || !data.user) throw new Error(error?.message || "Sign-in failed.");
    const user: UserProfile = { id: data.user.id, email: data.user.email ?? email, role: "OPERATOR" };
    setCurrentUser(user);
    return user;
  },

  /** DEVELOPMENT ONLY: refuses to run unless NEXT_PUBLIC_ENABLE_DEV_LOGIN=true at build time. */
  async login(email?: string): Promise<{ token: string; user: UserProfile }> {
    if (!DEV_LOGIN_ENABLED) throw new Error("Dev login is disabled.");
    const res = await fetch(`${API_BASE_URL}/api/v1/auth/login`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ email: email || "admin@griffin.internal" }),
    });
    if (!res.ok) throw new Error(await errorMessage(res));
    const data = await unwrap<{ token: string; user: UserProfile }>(res);
    setAuthToken(data.token, data.user);
    return data;
  },

  // Health (unauthenticated)
  async getHealth(): Promise<{ status: string; time: string }> {
    return unwrap(await fetch(`${API_BASE_URL}/healthz`));
  },
  async getReadiness(): Promise<{ status: string; database: string; time: string }> {
    return unwrap(await fetch(`${API_BASE_URL}/readyz`));
  },

  /** Component health; the endpoint may not exist yet (404), callers must render "unavailable". */
  getSystemStatus: (opts?: ReqOpts) => fetchWithAuth<SystemStatus>("/api/v1/system/status", opts),

  // Devices (404 means the feature is switched off on the server)
  getHosts: (opts?: ReqOpts) => fetchWithAuth<HostOverview>("/api/v1/hosts", opts),
  registerHost: (body: { name: string; kind: HostKind; capabilities: HostCapability[] }) =>
    fetchWithAuth<RegisteredHost>("/api/v1/hosts", { method: "POST", body: JSON.stringify(body) }),
  updateHost: (id: string, body: { paused?: boolean; capabilities?: HostCapability[]; set_capabilities?: boolean }) =>
    fetchWithAuth<{ message?: string }>(`/api/v1/hosts/${id}`, { method: "PATCH", body: JSON.stringify(body) }),
  revokeHost: (id: string) => fetchWithAuth<{ message?: string }>(`/api/v1/hosts/${id}`, { method: "DELETE" }),

  // Permissions (404 means the feature is switched off on the server; 409 means another device saved first)
  getPermissions: (opts?: ReqOpts) => fetchWithAuth<PolicyView>("/api/v1/permissions", opts),
  savePermissions: (policy: Policy, version: number) =>
    fetchWithAuth<PolicyView>("/api/v1/permissions", { method: "PUT", body: JSON.stringify({ policy, version }) }),
  listPermissionSuggestions: (opts?: ReqOpts) =>
    fetchWithAuth<PermissionSuggestion[]>("/api/v1/permissions/suggestions", opts),
  acceptPermissionSuggestion: (key: string) =>
    fetchWithAuth<{ accepted: boolean; rule: unknown }>("/api/v1/permissions/suggestions/accept", {
      method: "POST",
      body: JSON.stringify({ key }),
    }),
  dismissPermissionSuggestion: (key: string, permanent = false) =>
    fetchWithAuth<{ dismissed: boolean }>("/api/v1/permissions/suggestions/dismiss", {
      method: "POST",
      body: JSON.stringify({ key, permanent }),
    }),

  // Runner
  getRunnerStatus: (opts?: ReqOpts) => fetchWithAuth<RunnerStatus>("/api/v1/runner/status", opts),
  wakeRunner: () => fetchWithAuth<{ message?: string; status?: string }>("/api/v1/runner/wake", { method: "POST" }),

  // Tasks
  listTasks(params?: { status?: TaskStatus; limit?: number; offset?: number; before?: { createdAt: string; id: string }; parent_id?: string; archived?: boolean; summary?: boolean }, opts?: ReqOpts) {
    const q = new URLSearchParams();
    if (params?.archived) q.set("archived", "true");
    if (params?.status) q.set("status", params.status);
    if (params?.parent_id) q.set("parent_id", params.parent_id);
    if (params?.limit) q.set("limit", String(params.limit));
    if (params?.offset) q.set("offset", String(params.offset));
    if (params?.before) {
      q.set("before", params.before.createdAt);
      q.set("before_id", params.before.id);
    }
    if (params?.summary) q.set("summary", "true");
    const qs = q.toString();
    return fetchList<Task>(`/api/v1/tasks${qs ? `?${qs}` : ""}`, opts);
  },
  getTask: (id: string, opts?: ReqOpts) => fetchWithAuth<Task>(`/api/v1/tasks/${id}`, opts),
  createTask(payload: {
    goal: string;
    title?: string;
    manager_domain?: string;
    priority?: TaskPriority;
    parent_id?: string;
    input_payload?: Record<string, unknown>;
  }) {
    return fetchWithAuth<Task>("/api/v1/tasks", {
      method: "POST",
      body: JSON.stringify({
        title: (payload.title ?? payload.goal).trim().slice(0, 80),
        goal: payload.goal,
        manager_domain: payload.manager_domain ?? "JJ",
        priority: payload.priority ?? "NORMAL_P2",
        parent_id: payload.parent_id,
        input_payload: payload.input_payload ?? {},
      }),
    });
  },
  cancelTask: (id: string) => fetchWithAuth<unknown>(`/api/v1/tasks/${id}/cancel`, { method: "POST" }),
  /** Re-queues a failed or cancelled standalone task (409 for plans, subtasks and active tasks). */
  resumeTask: (id: string) => fetchWithAuth<Task>(`/api/v1/tasks/${id}/resume`, { method: "POST" }),
  /** Permanently deletes a finished task and its subtasks (409 while anything in it is still active). */
  deleteTask: (id: string) => fetchWithAuth<unknown>(`/api/v1/tasks/${id}`, { method: "DELETE" }),
  /** Hides a finished task, with its subtasks, from the normal list (409 while anything in it is still active). */
  archiveTask: (id: string) => fetchWithAuth<unknown>(`/api/v1/tasks/${id}/archive`, { method: "POST" }),
  unarchiveTask: (id: string) => fetchWithAuth<unknown>(`/api/v1/tasks/${id}/unarchive`, { method: "POST" }),
  /** Permanently deletes every archived task. Returns how many were deleted. */
  deleteArchivedTasks: () => fetchWithAuth<{ deleted: number }>("/api/v1/tasks/archived/delete", { method: "POST" }),
  getTaskEvents: (id: string, opts?: ReqOpts) => fetchList<TaskEvent>(`/api/v1/tasks/${id}/events`, opts),
  getRecentTaskEvents: (id: string, limit = 200, opts?: ReqOpts) =>
    fetchWithAuth<TaskEventStreamResponse>(`/api/v1/tasks/${id}/events?latest=${limit}`, opts),
  getEarlierTaskEvents: (id: string, beforeSeq: number, limit = 200, opts?: ReqOpts) =>
    fetchWithAuth<TaskEventStreamResponse>(`/api/v1/tasks/${id}/events?before_seq=${beforeSeq}&latest=${limit}`, opts),
  streamTaskEvents: (id: string, after: number, wait = 20, opts?: ReqOpts) =>
    fetchWithAuth<TaskEventStreamResponse>(`/api/v1/tasks/${id}/events?after=${after}&wait=${wait}`, opts),
  getWorkforceBoard: (opts?: ReqOpts) => fetchWithAuth<WorkforceBoard>("/api/v1/workforce/board", opts),
  getUsage: (days = 1, opts?: ReqOpts) => fetchWithAuth<UsageReport>(`/api/v1/usage?days=${days}`, opts),
  getMorningShadow: (opts?: ReqOpts) => fetchWithAuth<MorningShadowStatus>("/api/v1/brief/shadow", opts),
  getMemoryDoc: (kind: MemoryDoc["kind"], opts?: ReqOpts) => fetchWithAuth<MemoryDoc>(`/api/v1/memory/${kind}`, opts),
  saveMemoryDoc: (kind: MemoryDoc["kind"], content: string, baseVersion: number) =>
    fetchWithAuth<{ kind: MemoryDoc["kind"]; version: number; updated_at: string }>(`/api/v1/memory/${kind}`, {
      method: "PUT",
      body: JSON.stringify({ content, base_version: baseVersion }),
    }),
  listMemoryDocVersions: async (kind: MemoryDoc["kind"], opts?: ReqOpts): Promise<MemoryDocVersion[]> => {
    const res = await fetchWithAuth<{ versions: MemoryDocVersion[] }>(`/api/v1/memory/${kind}/versions`, opts);
    return res.versions ?? [];
  },
  getMemoryDocVersion: (kind: MemoryDoc["kind"], version: number, opts?: ReqOpts) =>
    fetchWithAuth<MemoryDocVersion>(`/api/v1/memory/${kind}/versions/${version}`, opts),
  getTaskAttempts: (id: string, opts?: ReqOpts) => fetchList<TaskAttempt>(`/api/v1/tasks/${id}/attempts`, opts),

  // Orchestrator
  submitOrchestratorRequest: (requestText: string, priority?: TaskPriority) =>
    fetchWithAuth<SubmitResult>("/api/v1/orchestrator/requests", {
      method: "POST",
      body: JSON.stringify({ request_text: requestText, priority }),
    }),
  /**
   * Sends a chat message to JJ. Callers should retain and reuse the key when retrying the same
   * turn; a fresh key is generated only when none was supplied. Throws JJEndpointUnavailable on 404.
   */
  async sendJJMessage(req: JJMessageRequest): Promise<JJMessageResult> {
    try {
      return await fetchWithAuth<JJMessageResult>("/api/v1/jj/messages", {
        method: "POST",
        body: JSON.stringify({ ...req, idempotency_key: req.idempotency_key ?? crypto.randomUUID() }),
      });
    } catch (e) {
      if (e instanceof ApiError && e.status === 404) throw new JJEndpointUnavailable();
      throw e;
    }
  },
  /** Reverses one agent action, once. Non-2xx (ApiError) means it could not be undone. */
  undoAgentAction: (undoId: string) => fetchWithAuth<unknown>(`/api/v1/jj/undo/${encodeURIComponent(undoId)}`, { method: "POST" }),
  /** The owner's recent JJ conversations, newest first. */
  async listJJConversations(): Promise<JJConversationSummary[]> {
    const r = await fetchWithAuth<{ conversations?: JJConversationSummary[] }>("/api/v1/jj/conversations");
    return r.conversations ?? [];
  },
  /** Every stored turn of one conversation, oldest first. ApiError 404 if it is not the owner's. */
  async getJJConversationTurns(id: string): Promise<JJStoredTurn[]> {
    const r = await fetchWithAuth<{ turns?: JJStoredTurn[] }>(`/api/v1/jj/conversations/${encodeURIComponent(id)}/turns`);
    return (r.turns ?? []).map((t) => ({ ...t, actions: t.actions ?? [] }));
  },
  listManagers: () => fetchList<Manager>("/api/v1/managers"),
  /**
   * One spoken turn: a quick answer, a task command (list, cancel, delete, approvals) or a hand-off of real work.
   * A change comes back with a confirm_token; send it back with {confirm: {token, yes}} when the owner answers.
   */
  voiceTurn: (body: { text?: string; history?: JJHistoryTurn[]; confirm?: { token: string; yes: boolean } }) =>
    fetchWithAuth<VoiceTurnResult>("/api/v1/voice/turn", { method: "POST", body: JSON.stringify({ ...body, unlocked: true }) }),
  /** A few seconds of speech about a task, for the Listen page (what a notification tap plays). */
  getSpokenSummary: (taskId: string) =>
    fetchWithAuth<{ text: string; case: "answer" | "summary" | "empty" | "failed" | "approval" | "running"; task_id: string; title: string; status: TaskStatus }>(
      `/api/v1/tasks/${taskId}/spoken-summary`,
    ),
  /** Continues a finished task: the message joins that task's thread and starts from what was said. */
  followUp: (taskId: string, message: string) =>
    fetchWithAuth<{ kind: "conversation" | "objective"; conversation_id: string; task_id?: string; orchestration?: { id: string; root_task_id?: string } }>(
      `/api/v1/tasks/${taskId}/follow-ups`,
      { method: "POST", body: JSON.stringify({ message, idempotency_key: crypto.randomUUID() }) },
    ),

  // The top manager's name (JJ by default)
  getManagerName: () => fetchWithAuth<ManagerNameSetting>("/api/v1/settings/manager-name"),
  putManagerName: (name: string) =>
    fetchWithAuth<ManagerNameSetting>("/api/v1/settings/manager-name", {
      method: "PUT",
      body: JSON.stringify({ manager_name: name }),
    }),

  // Inbound call screening settings
  getCallSettings: () => fetchWithAuth<{ inbound_calls_enabled: boolean }>("/api/v1/settings/calls"),
  putCallSettings: (enabled: boolean) =>
    fetchWithAuth<{ inbound_calls_enabled: boolean }>("/api/v1/settings/calls", {
      method: "PUT",
      body: JSON.stringify({ inbound_calls_enabled: enabled }),
    }),

  // Verified internship listings (read by code from Internshala, Unstop and InternDock)
  listListings: (opts?: ReqOpts) => fetchList<Listing>(`/api/v1/listings`, opts),
  closeListing: (id: string) => fetchWithAuth<unknown>(`/api/v1/listings/${id}/close`, { method: "POST" }),
  /** Prepares (or, for a package that still needs you, prepares again) the application package for one listing. Sends nothing. */
  prepareListing: (id: string) => fetchWithAuth<ApplicationPackage>(`/api/v1/listings/${id}/prepare`, { method: "POST" }),
  /** Queues a browser auto-apply task for a listing using its prepared package. */
  applyListing: (id: string) => fetchWithAuth<{ task_id: string; status: string }>(`/api/v1/listings/${id}/apply`, { method: "POST" }),
  getListingPackage: (listingId: string) => fetchWithAuth<ApplicationPackage>(`/api/v1/listings/${listingId}/package`),
  getPackage: (id: string) => fetchWithAuth<ApplicationPackage>(`/api/v1/packages/${id}`),

  // Approvals
  listApprovals: (status?: ApprovalStatus, opts?: ReqOpts) =>
    fetchList<Approval>(`/api/v1/approvals${status ? `?status=${status}` : ""}`, opts),
  listApprovalPage: (status: ApprovalStatus | undefined, limit: number, before?: { createdAt: string; id: string }, opts?: ReqOpts) => {
    const q = new URLSearchParams();
    if (status) q.set("status", status);
    q.set("limit", String(limit));
    if (before) {
      q.set("before", before.createdAt);
      q.set("before_id", before.id);
    }
    return fetchList<Approval>(`/api/v1/approvals?${q}`, opts);
  },
  countApprovals: (status?: ApprovalStatus, opts?: ReqOpts) =>
    fetchWithAuth<{ count: number }>(`/api/v1/approvals/count${status ? `?status=${status}` : ""}`, opts),
  respondApproval: (id: string, approve: boolean, reason?: string) =>
    fetchWithAuth<unknown>(`/api/v1/approvals/${id}/respond`, {
      method: "POST",
      body: JSON.stringify({ decision: approve ? "APPROVE" : "REJECT", reason: reason ?? "" }),
    }),
  /** Changes the text of a message waiting for approval; the approval then covers the edited text. */
  editApproval: (id: string, text: string) =>
    fetchWithAuth<Approval>(`/api/v1/approvals/${id}`, { method: "PATCH", body: JSON.stringify({ text }) }),
  /** Converse with JJ to iterate on and revise the draft or application package */
  chatReviseApproval: (id: string, instruction: string) =>
    fetchWithAuth<Approval>(`/api/v1/approvals/${id}/chat`, { method: "POST", body: JSON.stringify({ instruction }) }),
  /** Apply one revision instruction across a group of selected pending approvals */
  batchReviseApprovals: (ids: string[], instruction: string) =>
    fetchWithAuth<{ revised: number; failed: number; total: number; items: Approval[]; results: { id: string; success: boolean; error?: string }[] }>(
      `/api/v1/approvals/batch-revise`,
      { method: "POST", body: JSON.stringify({ ids, instruction }) },
    ),
  batchRespondApprovals: (approve: boolean, ids?: string[], reason?: string) =>
    fetchWithAuth<{ approved: number; rejected: number; failed: number; total: number }>(`/api/v1/approvals/batch`, {
      method: "POST",
      body: JSON.stringify({ decision: approve ? "APPROVE" : "REJECT", reason: reason ?? "", ids }),
    }),

  // Outreach
  listCampaigns: (opts?: ReqOpts) => fetchList<OutreachCampaign>(`/api/v1/outreach/campaigns`, opts),
  createCampaign: (body: { name: string; goal?: string; channel: OutreachCampaign["channel"] }) =>
    fetchWithAuth<OutreachCampaign>(`/api/v1/outreach/campaigns`, { method: "POST", body: JSON.stringify(body) }),
  updateCampaign: (id: string, body: { status?: OutreachCampaign["status"]; limits?: OutreachLimits }) =>
    fetchWithAuth<OutreachCampaign>(`/api/v1/outreach/campaigns/${id}`, { method: "PATCH", body: JSON.stringify(body) }),
  listTargets: (campaignId: string, opts?: ReqOpts) =>
    fetchList<OutreachTarget>(`/api/v1/outreach/campaigns/${campaignId}/targets`, opts),
  listTargetPage: (campaignId: string, status: OutreachStatus | undefined, limit: number, before?: { updatedAt: string; id: string }, opts?: ReqOpts) => {
    const q = new URLSearchParams({ limit: String(limit) });
    if (status) q.set("status", status);
    if (before) { q.set("before", before.updatedAt); q.set("before_id", before.id); }
    return fetchList<OutreachTarget>(`/api/v1/outreach/campaigns/${campaignId}/targets?${q}`, opts);
  },
  /** Writes first drafts for up to ten people who are still only "found". */
  draftCampaign: (id: string) =>
    fetchWithAuth<{ drafted: number; failed: number; remaining: number }>(`/api/v1/outreach/campaigns/${id}/draft`, { method: "POST" }),
  addTargets: (campaignId: string, targets: { name: string; handle: string; info?: string }[]) =>
    fetchWithAuth<{ added: number; received: number }>(`/api/v1/outreach/campaigns/${campaignId}/targets`, {
      method: "POST",
      body: JSON.stringify({ targets }),
    }),
  updateTarget: (id: string, body: { status?: OutreachStatus; draft?: string; notes?: string }) =>
    fetchWithAuth<OutreachTarget>(`/api/v1/outreach/targets/${id}`, { method: "PATCH", body: JSON.stringify(body) }),
  /** The campaign as a CSV file's text, for a spreadsheet. */
  exportCampaign: async (id: string): Promise<string> => {
    const token = await resolveAuthToken();
    const res = await fetch(`${API_BASE_URL}/api/v1/outreach/campaigns/${id}/export.csv`, { headers: token ? { Authorization: `Bearer ${token}` } : {} });
    if (!res.ok) throw new Error(`Could not export (HTTP ${res.status}).`);
    return res.text();
  },

  // Artifacts
  listArtifacts: (taskId?: string, opts?: ReqOpts) =>
    fetchList<Artifact>(`/api/v1/artifacts${taskId ? `?task_id=${taskId}` : ""}`, opts),
  getPresignedUrl: (id: string) => fetchWithAuth<{ url: string; expires_at: string }>(`/api/v1/artifacts/${id}/presign`),
  getArtifact: (id: string, opts?: ReqOpts) => fetchWithAuth<Artifact>(`/api/v1/artifacts/${id}`, opts),
  /** Living lists: Markdown files a task or you can keep adding to. */
  createList: (title: string, content?: string) => fetchWithAuth<Artifact>("/api/v1/lists", { method: "POST", body: JSON.stringify({ title, content }) }),
  updateArtifactText: (id: string, text: string, mode: "append" | "replace") =>
    fetchWithAuth<Artifact>(`/api/v1/artifacts/${id}/text`, { method: "PUT", body: JSON.stringify({ text, mode }) }),
  async getArtifactText(id: string, opts?: ReqOpts): Promise<string> {
    const token = await resolveAuthToken();
    const res = await fetch(`${API_BASE_URL}/api/v1/artifacts/${id}/download`, { headers: token ? { Authorization: `Bearer ${token}` } : {}, signal: opts?.signal });
    if (!res.ok) throw new ApiError(await errorMessage(res), res.status);
    return res.text();
  },
  /** A file's bytes, through the API (the storage bucket needs no browser access rules this way). */
  async getArtifactBytes(id: string, opts?: ReqOpts): Promise<{ bytes: Uint8Array; contentType: string }> {
    const token = await resolveAuthToken();
    const res = await fetch(`${API_BASE_URL}/api/v1/artifacts/${id}/download`, { headers: token ? { Authorization: `Bearer ${token}` } : {}, signal: opts?.signal });
    if (!res.ok) throw new ApiError(await errorMessage(res), res.status);
    return { bytes: new Uint8Array(await res.arrayBuffer()), contentType: res.headers.get("Content-Type") ?? "application/octet-stream" };
  },

  // The Vault: documents you may need on your phone (sensitive ones are encrypted on your device first)
  listVault: (opts?: ReqOpts) => fetchList<VaultEntry>("/api/v1/vault", opts),
  addVault: (form: FormData) => fetchWithAuth<{ duplicate: boolean; entry: VaultEntry }>("/api/v1/vault", { method: "POST", body: form }),
  listVaultMisses: (opts?: ReqOpts) => fetchList<VaultMiss>("/api/v1/vault/misses", opts),
  resolveVaultMiss: (id: string) => fetchWithAuth<unknown>(`/api/v1/vault/misses/${id}`, { method: "DELETE" }),
  deleteArtifact: (id: string) => fetchWithAuth<unknown>(`/api/v1/artifacts/${id}`, { method: "DELETE" }),
  async uploadArtifact(file: File, taskId?: string): Promise<Artifact> {
    const form = new FormData();
    if (taskId) form.append("task_id", taskId);
    form.append("title", file.name);
    form.append("file", file);
    return fetchWithAuth<Artifact>("/api/v1/artifacts/upload", { method: "POST", body: form });
  },

  // Research Engine
  createResearchRun: (body: ResearchRequest) =>
    fetchWithAuth<ResearchRun>("/api/v1/research", { method: "POST", body: JSON.stringify(body) }),
  listResearchRuns(params?: { limit?: number; summary?: boolean; before?: { createdAt: string; id: string } }, opts?: ReqOpts) {
    const q = new URLSearchParams();
    if (params?.limit) q.set("limit", String(params.limit));
    if (params?.summary) q.set("summary", "true");
    if (params?.before) {
      q.set("before", params.before.createdAt);
      q.set("before_id", params.before.id);
    }
    const qs = q.toString();
    return fetchList<ResearchRun>(`/api/v1/research${qs ? `?${qs}` : ""}`, opts);
  },
  getResearchRun: (id: string, opts?: ReqOpts) => fetchWithAuth<ResearchRun>(`/api/v1/research/${id}`, opts),
  pauseResearchRun: (id: string) => fetchWithAuth<{ status: string }>(`/api/v1/research/${id}/pause`, { method: "POST" }),
  resumeResearchRun: (id: string) => fetchWithAuth<ResearchRun>(`/api/v1/research/${id}/resume`, { method: "POST" }),
  cancelResearchRun: (id: string) => fetchWithAuth<{ status: string }>(`/api/v1/research/${id}/cancel`, { method: "POST" }),
  getResearchEvidence: (id: string, opts?: ReqOpts) => fetchList<EvidenceItem>(`/api/v1/research/${id}/evidence`, opts),

  // Company Intelligence
  listCompanies: (params?: { limit?: number }, opts?: ReqOpts) =>
    fetchList<CompanyCard>(`/api/v1/companies${params?.limit ? `?limit=${params.limit}` : ""}`, opts),
  getCompany: (id: string, opts?: ReqOpts) =>
    fetchWithAuth<CompanyDetail>(`/api/v1/companies/${encodeURIComponent(id)}`, opts),

  // Alumni (filters are server-side; meets_cutoff comes from the server)
  listAlumni(params?: AlumniFilters, opts?: ReqOpts) {
    const q = new URLSearchParams();
    if (params?.grad_year_max != null) q.set("grad_year_max", String(params.grad_year_max));
    if (params?.role_family) q.set("role_family", params.role_family);
    if (params?.company?.trim()) q.set("company", params.company.trim());
    if (params?.country?.trim()) q.set("country", params.country.trim());
    if (params?.campus?.trim()) q.set("campus", params.campus.trim());
    if (params?.acm_vit_affiliation?.trim()) q.set("acm_vit_affiliation", params.acm_vit_affiliation.trim());
    if (params?.priority_tier?.trim()) q.set("priority_tier", params.priority_tier.trim());
    if (params?.seniority?.trim()) q.set("seniority", params.seniority.trim());
    if (params?.graduation_eligibility?.trim()) q.set("graduation_eligibility", params.graduation_eligibility.trim());
    if (params?.professional_function?.trim()) q.set("professional_function", params.professional_function.trim());
    if (params?.contactability_status?.trim()) q.set("contactability_status", params.contactability_status.trim());
    if (params?.min_classification_confidence != null) q.set("min_classification_confidence", String(params.min_classification_confidence));
    if (params?.search?.trim()) q.set("search", params.search.trim());
    if (params?.sort_by_priority) q.set("sort_by_priority", "true");
    if (params?.do_not_contact != null) q.set("do_not_contact", String(params.do_not_contact));
    if (params?.limit) q.set("limit", String(params.limit));
    const qs = q.toString();
    return fetchList<AlumniCard>(`/api/v1/alumni${qs ? `?${qs}` : ""}`, opts);
  },
  updateAlumnus: (id: string, body: { contact_state?: ContactState; do_not_contact?: boolean }) =>
    fetchWithAuth<AlumniCard>(`/api/v1/alumni/${encodeURIComponent(id)}`, { method: "PATCH", body: JSON.stringify(body) }),
  verifyAlumnus: (id: string, body: AlumniVerification) =>
    fetchWithAuth<AlumniCard>(`/api/v1/alumni/${encodeURIComponent(id)}/verification`, { method: "PATCH", body: JSON.stringify(body) }),
  importAlumni: () => fetchWithAuth<AlumniImportResult>("/api/v1/alumni/import", { method: "POST" }),
  proposeAlumniOutreach: (id: string, body: { draft_text: string; channel: OutreachChannel }) =>
    fetchWithAuth<{ approval: Approval; person: AlumniCard }>(`/api/v1/alumni/${encodeURIComponent(id)}/outreach`, {
      method: "POST",
      body: JSON.stringify(body),
    }),
  getAlumniDraft: (id: string) =>
    fetchWithAuth<DraftProposal>(`/api/v1/alumni/${encodeURIComponent(id)}/draft`),

  // VIT Alumni Campaign & Prospecting
  getVITCampaignStats: () =>
    fetchWithAuth<VITCampaignStats>("/api/v1/campaigns/vit-alumni/stats"),
  getVITCampaignQueue: (limit = 25) =>
    fetchWithAuth<VITCampaignTarget[]>(`/api/v1/campaigns/vit-alumni/queue?limit=${limit}`),
  buildVITQueue: () =>
    fetchWithAuth<VITQueueBuild>("/api/v1/campaigns/vit-alumni/build-queue", { method: "POST" }),
  updateVITTargetAction: (id: string, action: "approve" | "sent_manually" | "reply" | "dnc") =>
    fetchWithAuth<{ status: string; action: string }>(`/api/v1/campaigns/vit-alumni/targets/${encodeURIComponent(id)}`, {
      method: "PATCH",
      body: JSON.stringify({ action }),
    }),
  getLinkedInQueries: () =>
    fetchWithAuth<LinkedInSearchQuery[]>("/api/v1/alumni/search-query"),

  // Scorecard stream
  streamScorecard: (after?: number, wait?: number) => {
    const q = new URLSearchParams();
    if (after != null) q.set("after", String(after));
    if (wait != null) q.set("wait", String(wait));
    const qs = q.toString();
    return fetchWithAuth<{ verdicts: TaskQuality[]; next: number }>(`/api/v1/scorecard/stream${qs ? `?${qs}` : ""}`);
  },

  // Roadblocks
  listRoadblocks: () => fetchWithAuth<{ roadblocks: Roadblock[] }>("/api/v1/roadblocks"),
  respondRoadblock: (id: string, answer: string, via?: "web" | "android" | "voice") =>
    fetchWithAuth<{ roadblock: Roadblock }>(`/api/v1/roadblocks/${encodeURIComponent(id)}/respond`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ answer, via: via ?? "web" }),
    }),
};
