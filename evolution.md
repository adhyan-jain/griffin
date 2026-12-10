# Griffin Product & Architectural Evolution (evolution.md)

> *"No plan survives first contact with the compiler and the database. This document chronicles how Griffin actually changed from concept to implementation, the assumptions that failed, the pivots that succeeded, and the architectural shifts discovered while building."*

---

## 1. Timeline of Eras & Key Pivots

```mermaid
timeline
    title Griffin Architectural Evolution
    Epoch 0 : Conceptual Blueprint : Abstract Workforce : Direct API Keys Assumed
    Epoch 1 : Infrastructure Pivot : AWS Credit Opportunity : EC2 ap-south-1 Evaluation
    Epoch 2 : The Primary Provider Pivot : Antigravity CLI Discovery : Zero API Billing Architecture
    Epoch 3 : Cloud Runner Validation (Phase 0.5) : Empirical Linux Benchmarking : 2-Worker Concurrency Model : Staged AWS SSM Automation
    Epoch 4 : Core Engine Implementation (Phase 1) : 11-State DAG Lifecycle : PostgreSQL SKIP LOCKED : RLS Isolation Tested
    Epoch 5 : Primary AI Provider Integration (Phase 2) : Subprocess Process Groups : Pure argv Injection Defense : Zero Paid Fallback Enforced
    Epoch 6 : The Scale-to-Zero Pivot (Cost Amendment) : Decoupled Serverless API : EC2 On-Demand Compute : Atomic Pre-Shutdown Check
    Epoch 7 : The Multi-Agent Workforce (Phase 3) : Kahn's DAG Validation : 11 Specialist Managers : Immutable Worker Versioning
    Future Epochs : Phase 4 (Next.js PWA) : Phase 5 (Production Hardening)
```

---

## 2. Detailed Chronicle of Changes

### Epoch 0: The Conceptual Blueprint (Theory)
- **Initial Assumption**: Griffin was conceived as an intelligent workforce with **JJ** as Chief of Staff and 11 specialist domain managers (Career, Research, Engineering, etc.). The initial assumption was that the system would call commercial model APIs (Google AI Studio, OpenAI, Anthropic) directly via REST endpoints using per-token billing, or run as a local CLI tool on the user's laptop.
- **The Reality Flaw**: 
  1. *Cost*: A continuous, autonomous 24/7 workforce performing multi-turn research, email drafting, code reviews, and periodic cron scans would burn hundreds of dollars per month in per-token API fees.
  2. *Availability*: A local CLI tool tethered execution to the user's laptop. If the laptop slept, closed, or lost Wi-Fi, background operations would halt.
- **Outcome**: The requirement became: **The cloud workforce must run 24/7 without requiring the laptop to stay online, but without accumulating per-token API bills.**

---

### Epoch 1: The AWS Credit Opportunity (Infrastructure Pivot)
- **What Changed**: The user identified that their personal AWS account had active promotional/free credits available.
- **The Evaluation**:
  - Investigated running a persistent virtual machine in **AWS Mumbai (`ap-south-1`)** to minimize network latency to Indian endpoints.
  - Audited Graviton2 ARM64 instances: `t4g.small` (2 GiB RAM, $8.28/mo), `t4g.medium` (4 GiB RAM, $16.35/mo), and `t4g.large` (8 GiB RAM, $32.70/mo).
  - Factored in encrypted `gp3` storage ($2.40/mo), IPv4 addressing, snapshots, and data transfer.
- **The Pivot**:
  - Deploy Griffin on **`t4g.medium`** during the promotional credit period (100% credit-eligible, net out-of-pocket: **$0.00**).
  - Architect a clean downscaling path to **`t4g.small`** ($10.68–$14.33/mo total) once credits expire.
  - Replace traditional public SSH (port 22) with **AWS Systems Manager (SSM) Session Manager**, closing all inbound administrative ports.

---

### Epoch 2: The Antigravity Primary Breakthrough (Provider Pivot)
- **The Critical Investigation**:
  - The user requested: *Can Griffin use the Google Antigravity CLI (`agy`) under my existing personal Antigravity subscription as its PRIMARY cloud reasoning engine instead of per-token API keys?*
- **What We Discovered in Official Documentation**:
  1. **Remote SSH OAuth Flow**: When `agy` runs in a remote, headless environment without a browser display, it prints an authorization URL. The user logs in via their laptop browser, copies an authorization code, and pastes it into the remote terminal.
  2. **Headless Execution**: Non-interactive prompts execute with `agy -p "prompt" --output-format json` using disk-cached credentials without prompting or hanging.
  3. **Context Resumption**: Multi-turn conversation history is maintained natively across independent process runs using `--conversation <id>`.
  4. **Strict Schemas**: `--json-schema` natively constrains LLM output to match typed Go domain structs.
- **The Massive Product Shift**:
  - **Antigravity CLI was promoted from a local dev utility to the PRIMARY cloud execution provider.**
  - Direct paid model APIs were disabled by default (`allow_paid_fallback = false`).
  - Griffin became a system that offers **unlimited agent reasoning under an existing fixed subscription**, completely eliminating API bills.

---

### Epoch 3: Phase 0.5 Cloud Runner Proof-of-Concept (Empirical Validation)
- **The Reality Check**: Before writing any Go code or provisioning cloud VMs, we tested whether `agy` actually performs as advertised on Linux.
- **Empirical Findings on Linux**:
  - **Peak Memory RSS**: A single `agy` subprocess consumes **~235 MiB RSS** (lightweight because neural inference happens remotely in Google's cloud).
  - **CPU Utilization**: Consumed **0.650 seconds** of CPU time across a 15-second run (**~4.3% CPU load**).
  - **Concurrency Safety**: Two parallel worker runs completed in 14.44s wall-clock with distinct conversation IDs and zero lockfile collisions.
  - **Memory Headroom**: On a 4 GiB `t4g.medium`, two concurrent workers consume ~470 MiB, leaving **>2.6 GiB (64%) free memory headroom**.
- **Guardrail Enforced**:
  - We verified that the local AWS credentials profile (`<AWS_PROFILE>`) lacked EC2 permissions. In strict accordance with user rules, zero cloud resources were launched until explicit credentials and approvals are provided. Automated launch scripts were codified in [`infra/provision-ec2.sh`](infra/provision-ec2.sh) and [`infra/user-data.sh`](infra/user-data.sh).

---

### Epoch 4: Phase 1 Core Engine & Data Foundations (The Hard Truths of Building)
When we began writing Go code and SQL migrations in Phase 1, several assumptions from the initial architecture documents evolved:

#### 1. From 5 Naive States to 11 Explicit Lifecycle States
- *Original Plan*: Simple states (`PENDING`, `RUNNING`, `COMPLETED`, `FAILED`, `CANCELLED`).
- *The Problem*: In a distributed, asynchronous DAG engine, tasks wait for prerequisites, tasks pause for human approvals, tasks retry with exponential backoff, and tasks need output verification. Without explicit states, background workers and reapers race against each other.
- *The Evolution*: Introduced the full 11-state machine:
  `CREATED` $\rightarrow$ `ROUTED` $\rightarrow$ `QUEUED` $\rightarrow$ `RUNNING` $\rightarrow$ `WAITING_FOR_DEPENDENCY` $\rightarrow$ `VERIFYING` $\rightarrow$ `AWAITING_APPROVAL` $\rightarrow$ `RETRYING` $\rightarrow$ `COMPLETED` $\rightarrow$ `FAILED` $\rightarrow$ `CANCELLED`.

#### 2. The PostgreSQL Row Level Security (RLS) Superuser Trap
- *Original Plan*: Enable RLS on tables and assume `auth.uid() = user_id` handles tenant isolation.
- *The Discovery*: In PostgreSQL, superusers (such as the default `postgres` role) **silently bypass RLS policies**, even if `ENABLE ROW LEVEL SECURITY` is set!
- *The Evolution*: We added `FORCE ROW LEVEL SECURITY` across all tables, created an explicit non-superuser test role `griffin_test_user`, and verified in [`tests/rls_test.go`](tests/rls_test.go) that tenant isolation is strictly enforced at the database kernel level.

#### 3. Execution Attempt Tracking & Idempotent Upserts
- *Original Plan*: Insert a task attempt record when a task starts.
- *The Problem*: When a task completes or fails, inserting a second attempt row broke attempt counts and duplicated attempt history.
- *The Evolution*: Upgraded `task_attempts` to use atomic PostgreSQL upserts: `ON CONFLICT (id) DO UPDATE SET status = EXCLUDED.status, ...`, keeping start, heartbeat, duration, tokens, and errors in a single durable record per attempt.

#### 4. Package Decoupling (`httputil`)
- *Original Plan*: Keep HTTP response helpers inside `internal/api`.
- *The Problem*: Handlers in `internal/api/handlers` needed response helpers, but `internal/api/server.go` imported `handlers`, causing a Go circular package import cycle.
- *The Evolution*: Extracted response and error serialization into a dedicated [`internal/api/httputil`](internal/api/httputil/response.go) package, preserving clean directional dependency flow.

#### 5. Deterministic Mock Execution for Phase 1
- *Original Plan*: Some thought was given to stubbing CLI calls immediately.
- *The Problem*: Binding directly to external CLI binaries in Phase 1 would make database and queue engine unit tests flaky, slow, and dependent on network connectivity.
- *The Evolution*: Created a provider-neutral `TaskExecutor` interface and a deterministic [`MockExecutor`](internal/worker/mock_executor.go). This allowed testing 10 competing concurrent workers, lease timeouts, reaper recovery, and DAG unblocking in under 3 seconds with 100% determinism.

---

### Epoch 5: Phase 2 Antigravity Primary Execution Provider (The Subprocess Realities)
Integrating the real Google Antigravity CLI as Griffin's primary engine surfaced critical distributed systems realities:

#### 1. The Subprocess Zombie Problem & Process Group Isolation
- *The Issue*: When a task times out or is cancelled, calling `cmd.Process.Kill()` only kills the parent `agy` process PID. Any subagents, compilers, or child tool processes spawned by `agy` become orphan zombies attached to PID 1, consuming CPU and memory.
- *The Evolution*: Configured `cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}` to give every task attempt a dedicated process group. When terminating, Griffin sends `SIGTERM` to `-pgid`, waits a 5-second graceful window, and escalates to `SIGKILL` to `-pgid`, followed by `cmd.Wait()` to guarantee complete kernel reaping.

#### 2. Shell Injection Defense via Pure `argv` Tokens
- *The Issue*: Passing complex task goals, user prompts, and JSON schemas through shell wrappers (`bash -c`) introduces severe argument injection vulnerabilities when user text contains metacharacters (`"`, `;`, `$()`, `|`).
- *The Evolution*: Eliminated all shell wrappers. All executions assemble discrete argument slices (`[]string{"-p", prompt, "--output-format", "json", ...}`) passed directly to `execve` syscalls.

#### 3. Scratchpad Isolation & Path Traversal Rejection
- *The Issue*: Workers need dedicated filesystem directories to prevent concurrent tasks from overwriting temporary files, but malicious or corrupted task identifiers could attempt directory traversal (`../`).
- *The Evolution*: Implemented [`WorkspaceManager`](internal/provider/antigravity/workspace.go) with `filepath.Clean` validation, verifying target directories strictly reside within `WORKSPACE_ROOT`. Directory mode is restricted to `0700` and payload files to `0600`.

#### 4. The Zero-Paid-Fallback Enforcement
- *The Issue*: If the Antigravity session expires, standard agent frameworks often fall back to paid API keys, silently charging the user's credit card.
- *The Evolution*: Griffin strictly halts on `ErrAuthenticationRequired`. The worker marks the task failed with `retryable: false`, records an `AUTHENTICATION_REQUIRED` event in PostgreSQL `task_events`, and alerts the operator. No paid API fallback exists.

#### 5. Two-Tier Testing Strategy
- *The Issue*: Running tests against the real `agy` CLI requires external network calls and takes ~20 seconds per turn.
- *The Evolution*: Separated testing into fast hermetic mock subprocess tests (using temporary bash scripts) and an opt-in live integration probe (`TestAntigravityLiveIntegration`) gated behind `GRIFFIN_ENABLE_LIVE_AGY_TEST=true`.

---

### Epoch 6: The Scale-to-Zero Pivot (Cost & Architecture Amendment)
- **The Financial Reality**: Even with promotional credits on AWS, keeping a dedicated VM running 24/7 incurs continuous billing. Once credits expire, compute on `t4g.medium` costs ~$16.35/month. For a personal AI workforce that is actively executing tasks 1 to 2 hours per day, running 24/7 means paying for 22+ hours of idle CPU.
- **The Decision**: Griffin must scale to zero on demand. The EC2 VM stops during idle windows and starts automatically when runnable tasks appear.
- **The Distributed Systems Discoveries**:
  1. *Decoupled API Ingress*: The public REST API cannot reside solely on the stoppable EC2 VM, or users would experience connection failures whenever the runner is asleep. Ingress is decoupled into a lightweight serverless entrypoint, while EC2 acts as an ephemeral execution runner.
  2. *Cold Boots and 202 Accepted*: Booting an EC2 instance from stopped to running takes 30–45 seconds. Synchronous HTTP responses would time out. The API shifts to asynchronous ingestion: returning `202 Accepted` with `X-Runner-Status: WAKEUP_SIGNALED` within 20ms.
  3. *The AWS Stopping State Trap*: Calling AWS `ec2:StartInstances` while an instance is still in the `stopping` transitional state throws `InvalidInstanceState`. The wake-up controller implements debounced polling with exponential backoff until the runner reaches `stopped` before issuing `StartInstances`.
  4. *The Simultaneous Task Arrival Shutdown Race*: If a task arrives just as the idle shutdown monitor enters draining or prepares to call the shutdown syscall, naive systems stop the machine and starve the newly arrived task until an external trigger. Griffin introduces an **atomic pre-shutdown recheck**: `CountRunnableTasks` is queried immediately before shutdown. If any task arrived or the check fails, shutdown is aborted, workers resume, and the monitor resets to `ACTIVE`.
  5. *Periodic Cron Scans without VM Cron*: Because the VM sleeps, OS-level cron cannot be relied upon to trigger scheduled tasks. AWS EventBridge Scheduler triggers `POST /api/v1/scheduler/tick` on the ingress API every minute, waking the runner when cron tasks are ready.
- **The Outcome**: Compute costs drop by >90% (to ~$1.34/mo for 2hr/day workloads), bringing total operating costs (including encrypted storage) to ~$4.13/mo.

---

### Epoch 7: Phase 3 JJ Orchestrator, Manager Framework & Agent Factory (The Realities of Hierarchical Delegation)
Implementing the multi-agent orchestration layer surfaced key distributed systems insights:

#### 1. Kahn's Algorithm DAG Cycle Defense
- *The Issue*: When an LLM generates a multi-step task breakdown, it can easily create circular dependency references (e.g. `Task A` requires `Task B`, and `Task B` requires `Task A`). If persisted, these tasks remain permanently trapped in `WAITING_FOR_DEPENDENCY`, deadlocking the workflow.
- *The Evolution*: Integrated Kahn's topological sort algorithm into `domain.ValidatePlan`. Plans with cycles or dangling prerequisite keys are detected in memory and rejected (`domain.PlanStatusRejected`) before creating database records.

#### 2. Root Task vs Child Task Lease Duality
- *The Issue*: In Phase 1, `CompleteTask` and `FailTask` strictly enforced `WHERE id = $id AND leased_by = $worker_id`. However, the root task representing JJ's overall orchestration is not claimed or leased by an ephemeral background worker. When JJ attempted to complete or fail the root task, the query affected 0 rows because `leased_by` was NULL.
- *The Evolution*: Refined the SQL completion/failure predicate to `WHERE id = $3 AND (leased_by = $4 OR manager_domain = 'JJ')`. This preserved worker lease invariants for child tasks while granting JJ authoritative completion rights over root tasks.

#### 3. Interlocking Dependencies with Sensitive Approval Gates
- *The Issue*: A child task may both depend on an earlier prerequisite AND require human approval (e.g., code deployment depending on build passing). If approval unblocking transitions directly to `QUEUED`, it prematurely executes before prerequisites complete. If it waits for dependencies first, humans are asked to approve obsolete tasks if dependencies fail.
- *The Evolution*: Griffin establishes state precedence: tasks requiring approval start in `AWAITING_APPROVAL`. When the user approves, `RespondToApproval` inspects `task_dependencies`. If prerequisites are still running, the task moves to `WAITING_FOR_DEPENDENCY`; if all prerequisites are completed, it unblocks to `QUEUED`.

#### 4. Specialist Worker Versioned Immutability & Audit Trail
- *The Issue*: Prompts and schema definitions evolve rapidly. Mutating worker definitions in-place destroys historical reproducibility: re-inspecting an old task execution would show prompts that weren't present when the task actually ran.
- *The Evolution*: The Agent Factory treats worker updates as append-only: updating a worker creates a new database row with `version = version + 1`, preserving the entire historical lineage. Every mutation records an entry in `agent_factory_audits` with actor attribution, timestamp, and JSON diffs.

#### 5. Circular Package Import Neutralization
- *The Issue*: The JJ planner needed to invoke `worker.TaskExecutor` to prompt AI models for plans, while `worker` imported `service.TaskEngine`. This created a Go import cycle (`service` $\rightarrow$ `worker` $\rightarrow$ `service`).
- *The Evolution*: Defined a consumer-side `PlanExecutor` interface inside `internal/service/planner.go` and implemented an adapter in `internal/worker/plan_adapter.go`, eliminating the circular package dependency.

### Epoch 8: Phase 4 AWS S3 Object Storage Integration (The Realities of Cloud File Persistence)
Phase 4 grounded Griffin's document and artifact storage in enterprise cloud object storage:

#### 1. Abandoning Google Drive for Direct AWS S3
- *The Issue*: Initial blueprints contemplated using Google Drive folders for file exchange. In practice, third-party desktop sync daemons are fragile, lack programmatic transaction boundaries, cannot provide signed URLs, and require interactive desktop sessions.
- *The Evolution*: Explicitly eliminated Google Drive from the architecture in favor of native AWS S3. S3 integrates directly with EC2 IAM instance profiles (`GriffinEC2WorkerRole`), requires zero permanent credentials, and supports instant presigned access.

#### 2. Dual-Persistence Architecture & Compensating Saga
- *The Issue*: Storing file blobs directly in PostgreSQL degrades database performance and bloats backups. However, storing files in S3 and metadata in PostgreSQL risks inconsistent split-brain states if the database write fails after the S3 upload finishes.
- *The Evolution*: Griffin implemented a Dual-Persistence model governed by a Compensating Saga: the payload streams to S3 first; if the subsequent PostgreSQL metadata insert fails, `StorageService` issues an immediate compensating `DeleteObject` against S3 in a detached background context, preventing orphaned cloud data.

#### 3. Task-Scoped Hierarchy & Directory Traversal Sanitation
- *The Issue*: Ad-hoc object keys risk name collisions, unauthorized overwrites, and directory traversal vulnerabilities if filenames contain `../../`.
- *The Evolution*: Enforced deterministic partitioning: `tasks/{task_id}/outputs/{sanitized_filename}`. All filenames are sanitized with `filepath.Base` and space-normalized.

#### 4. Fail-Fast Credential Verification
- *The Issue*: The default AWS SDK credentials chain can silently fall back to anonymous requests if local profiles or IAM roles are misconfigured, leading to confusing runtime 403 errors or unintended public writes.
- *The Evolution*: `storage.LoadAWSConfig` calls `Credentials.Retrieve()` and checks `creds.HasKeys()`. If credentials cannot be loaded, the system immediately returns `ErrAuthenticationFailed` on initialization.

---

## 3. Product Vision & Architecture Comparison

| Architectural Dimension | Initial Concept (Day 1) | Phase 1 (Engine Core) | Phase 2 (Antigravity Primary) | Scale-to-Zero (Epoch 6) | Phase 3 (Multi-Agent Workforce) | Phase 4 (S3 Storage Integration) |
| :--- | :--- | :--- | :--- | :--- | :--- | :--- |
| **Compute Model** | Local Laptop or Cloud | Dedicated 24/7 EC2 VM | Dedicated 24/7 EC2 VM | On-Demand Scale-to-Zero EC2 | On-Demand Scale-to-Zero EC2 | **On-Demand Scale-to-Zero EC2** |
| **Ingress Availability** | Coupled to host | Coupled to host | Coupled to host | Decoupled Serverless Ingress | Decoupled Serverless Ingress | **Decoupled Serverless Ingress** |
| **File / Object Storage**| Google Drive Sync Folder | Ephemeral local disk | Isolated scratch directories | Ephemeral scratchpads | Ephemeral scratchpads | **AWS S3 + PostgreSQL Dual-Persistence** |
| **Object Access Control**| Google Drive permissions | None | Local permissions (`0700`) | Local permissions (`0700`) | Local permissions (`0700`) | **Private Buckets + Presigned URLs (15m)** |
| **Cross-System Saga** | None | N/A | N/A | N/A | N/A | **Compensating Delete Pattern** |
| **Orchestration Layer** | Single monolithic prompt | None (Raw Tasks) | None (Raw Tasks) | Task engine queue | JJ Orchestrator (8 stages) | **JJ Orchestrator (8 stages)** |
| **Domain Delegation** | Flat agent list | Static domain tags | Static domain tags | Static domain tags | 11 Specialist Managers | **11 Specialist Managers** |
| **Worker Definitions** | None | Ad-hoc task payloads | Ad-hoc task payloads | Ad-hoc task payloads | Agent Factory (Immutable) | **Agent Factory (Immutable)** |
| **AI Execution Engine** | Commercial Model API Keys | MockExecutor in Go | Antigravity CLI (`agy`) | Antigravity CLI (`agy`) Primary | Antigravity Primary + AI Planner | **Antigravity Primary + AI Planner** |
| **API Token Cost** | Pay-per-token ($$$/month) | $0.00 (Mock Engine) | $0.00 model token cost | $0.00 model token cost | $0.00 model token cost | **$0.00 model token cost (Personal Sub)** |
| **EC2 Compute Cost** | N/A | ~$16.35/mo (always-on) | ~$16.35/mo (always-on) | ~$1.34/mo (91.8% savings) | ~$1.34/mo (91.8% savings) | **~$1.34/mo (91.8% savings)** |

---

## 4. Key Lessons Learned for Future Phases

1. **Subscriptions beat per-token APIs for background agents**: Running an agent workforce on pay-per-token APIs creates anxiety around looping prompts, large context windows, and periodic cron jobs. Running against a fixed monthly subscription transforms background AI into an ambient utility.
2. **Subprocesses require process groups**: When controlling external agent CLIs, never kill raw PIDs. Always use process groups (`Setpgid`) and send negative signals (`-pgid`) to cleanly eradicate child tool processes.
3. **Never allow silent paid fallbacks**: AI systems must fail fast and halt when subscription credentials expire. Silent failover to paid API endpoints leads to unexpected bill shock.
4. **PostgreSQL is all the message broker you need for V1**: Standard PostgreSQL row-level locks (`SELECT ... FOR UPDATE SKIP LOCKED`) provide crash resilience, transactional safety, and sub-millisecond polling with zero extra infrastructure.
5. **Pure `argv` slices neutralize prompt injection attacks against host OS**: Treating LLM prompts as raw data tokens rather than shell arguments keeps the host OS safe from execution attacks.
6. **Scale-to-zero requires atomic double-checking before machine power-off**: In distributed on-demand compute, task arrival is asynchronous to shutdown timers. Never initiate a system stop without an atomic database recheck immediately before the power syscall; otherwise, tasks submitted during draining will starve until an external stimulus occurs.
7. **DAG plans must be validated topologically before database persistence**: Never trust LLMs to produce non-cyclic dependencies. Validate with Kahn's algorithm before creating task records to prevent silent workflow deadlocks.
---

### Epoch 9: Final Product Completion, Hardening, and Cloud Release Sprint

- **Trigger**: Completion of Phase 4 S3 object storage; requirement for an intuitive, remotely accessible, production-grade web management console, live cloud verification, and cloud execution deployment runbooks.
- **Shift**:
  - **From**: CLI and cURL only operator interaction.
  - **To**: Next.js 15 TypeScript PWA Web Console with 10 management screens, live S3 integration test against `ap-south-1`, CORS and JWT web authentication, and production runbooks.
- **Key Implementation Details**:
  - **Web Console in `web/`**: Built with Next.js 15, TypeScript, Tailwind CSS, Lucide icons, and PWA manifest. Features Executive Dashboard, JJ Orchestrator Workspace, Task DAG Hierarchy, Task Details & Logs Inspector, Approvals Governance Inbox, S3 Artifacts Browser, Workforce Directory (11 managers), System Health, Operator Login, and Responsive Mobile Drawer/Navbar.
  - **CORS & Web Auth**: Implemented `internal/api/middleware/cors.go` and `internal/api/handlers/auth.go` (`POST /api/v1/auth/login`) with automatic foreign-key user provisioning and signed Supabase JWT issuance.
  - **Live Cloud Verification**: Verified `tests/s3_live_test.go` directly against real AWS S3 bucket `griffin-artifacts-<AWS_ACCOUNT_ID>-ap-south-1` in `ap-south-1` using `griffin-bootstrap` credentials with zero errors.
  - **Deployment Runbooks**: Authored `docs/DEPLOYMENT_RUNBOOK.md` and `docs/ANTIGRAVITY_CLOUD_RUNNER.md` detailing unattended Antigravity CLI authentication, DBus user lingering sessions, and EventBridge Scheduler configurations.

---

### Epoch 10: Two Modes (2026-11-07)

- **Trigger**: The plan made the laptop a host (ADR-072), but `agy` was still the only brain and the EC2 the only fallback, which left the phone with no way to act when the laptop was off.
- **Shift**:
  - **From**: devices as workers of one cloud brain, laptop first, phone driven only through the laptop.
  - **To**: brain and hands as separate ideas. The laptop is brain and hands when live; otherwise a text-only EC2 `agy` is the brain and an Android phone host is the hands.
- **What surfaced while writing it**: (1) skipping the agent's permission prompts on the laptop and offering a permission dashboard are contradictory unless enforcement moves below the agent, so the bypass-flag rejection of ADR-049/063 was narrowed, not dropped; (2) a dashboard served from the laptop fails exactly when phone mode is needed, so policy lives in the cloud; (3) UI automation through a cold `agy` per tap is too slow, so skill replay moved from nice-to-have to required; (4) a send interrupted by a device dropping must not be retried automatically.
- **What surfaced while building M2**: (5) presence cannot live on an `agents` row, so hosts got their own table; (6) the first host must not advertise what it cannot do: a host that claims `browser` without a browser would be handed steps it answers as plain text, the same false-completion failure the runner had in ADR-049, so the binary refuses unbacked capabilities; (7) work done by a host must not keep the cloud runner awake, which meant changing the runnable count, not just the wake call; (8) a host that is shut down mid-step must not mark the step failed, it must let the lease expire; (9) tests that use a superuser pool do not exercise row-level security, so the host routes were also run under the production roles.
- **Deploy without a laptop (2026-11-07)**: the owner asked to redeploy from the AWS console. Findings that shaped it: the master-only check had to live in the build's inline step (a check inside the repo could be edited away by the commit being deployed); the redeploy role must not be able to change the Lambda's configuration, so a feature flag (`HOSTS_ENABLED`) stays a manual console edit; the schema has to be expanded before the new binary starts or the server refuses to start; and a safety check is only worth having if a test shows it can fail, so the sandbox self-test is tested against a fake sandbox that isolates nothing.
- **Permissions (2026-11-07)**: writing the engine showed three things the plan had glossed. (1) With "most specific rule wins", an app-level "allow" must be narrower than a class-level "ask" or it loses; so the dashboard writes app and contact rules as app+send and contact+send. (2) "Never" has to win ties, otherwise a broad allow can undo a narrow block. (3) A host that has not yet received the policy must deny, not fall back to a default, because the owner may have switched reading off. Also: the policy has no consumer until hands exist, so the honest status is "enforced by nothing in production yet", and the docs say so.

---

### Epoch 11: Hands (2026-11-08)

- **Trigger**: the owner's end goal: reach WhatsApp and other apps from the phone or the laptop, whichever suits the job, and have workers for ordinary things like web search. The permission engine had no tool that called it.
- **Shift**:
  - **From**: hosts that only run text steps and fail anything that needs the owner's say-so.
  - **To**: hosts with hands. Each capability a step requires decides the device: files, browser and shell are the laptop's; phone apps are the phone's; WhatsApp and the web work from either and prefer the laptop.
- **What surfaced while building it**: (1) an approval has to be bound to the exact action (a digest of recipient and text), or one yes could cover a different message; (2) "try the other driver" is only safe before anything is sent, so failure after the send is a hard stop rather than a fallback; (3) the planner's first draft read "Google Antigravity" in an ordinary research request as a search command, which the existing integration test caught, so "google" now counts only as a command at the start of a request; (4) the first browser cleanup returned before Chrome had exited, which would have kept the WhatsApp profile locked for the next job; the test suite's temp-folder cleanup exposed it; (5) an action a model composed from text is not what the owner intended unless the owner's own words named that person.
- **Honest status**: everything is verified against stand-ins (a fake WhatsApp page in a real browser, a fake phone, a fake search engine). The first run on the owner's real account, phone and search provider is a guided check, not an assumption.



---

### Epoch 12: Outreach and use of any device (2026-11-13)

- **Trigger**: the owner wanted Griffin to run cold-mail and application campaigns end to end in the background, using their own laptop and phone like a person would (not per-app APIs), with the owner approving or tuning each message, plus a product fit to publish.
- **Shift**:
  - **From**: WhatsApp and Instagram hands, a Markdown list as the "tracker", approvals that could only be accepted or rejected, objectives that always ran at once.
  - **To**: a general browser hand, a database-backed outreach engine with limits and reply tracking, editable approvals, and a discuss-then-go-ahead conversation.
- **What surfaced while building it**: (1) the phone never registered as a device, so "Devices shows only my laptop" was a missing feature, not a bug; (2) the ringer flipping was our own volume muting on every listen restart; (3) the approval page never showed the draft; (4) a model deciding what is "irreversible" is not enough against a hostile page, so the code decides too; (5) an approval must bind to the whole recorded script and the page must still match at replay.
- At this stage the phone-side device-use hand and Gmail/LinkedIn behavior still needed live validation.

---

### Epoch 13: Phone-First Operating System Transformation (Nov 18 - Nov 19)

- **Trigger**: Transitioning from a laptop-reliant assistant to a full phone-first personal operating system with observable multi-model reasoning and safe telephony.
- **Shift**:
  - **From**: Hardcoded `agy` provider lock, blind `firstOrNull()` contact matching on Android, fragmented recurring automation cards, and unguided in-flight runs.
  - **To**: Dual-engine routing (`claude -p` alongside `agy`), observable dynamic planning (`PlanPayload.PlannerMode`), strict telephony contact disambiguation with fail-closed clarification requests, in-flight directive steering (`steering_notes`), and persistent recurring threads (`thread_id`).
- **Key Implementation Details**:
  - Added migration `000012_task_attempt_telemetry` tracking `planned_provider`, `actual_provider`, `model`, `exit_code`, `termination_reason`, and `usage`.
  - Upgraded Android telephony in `Contacts.kt` and `PhoneRunner.kt` to fail closed when multi-contact matches occur.
  - Implemented interactive approval revision drawers allowing in-place pitch editing with AI refinement.

---

### Epoch 14: Autonomous Proactive Operator Architecture (Nov 19)

- **Trigger**: Evolving Griffin from a passive, request-reply assistant into an autonomous, self-steering personal operator that anticipates needs, surfaces actionable opportunities, and closes operational loops.
- **Shift**:
  - **From**: Waiting for user-initiated prompts in JJ chat, static scrapers that merely dump text to files, and follow-up timestamps that only print passive lines in morning logs.
  - **To**: Autonomous vigilance. Real-time Android notification ingestion, dual-phase daily operator cadence (Morning Briefing at 08:00 IST + Evening Debrief at 21:00 IST), auto-staging opportunity pipeline with tailored resume collateral, and an adaptive follow-up watchdog that auto-drafts nudges.
- **Key Implementation Details**:
  - **Inbound Event Triage Ledger (`inbound_events` & migration 000013)**: Ingests notification payloads from Android (`NotificationReader`) and hosts, evaluating assessment platforms (Codility, HackerRank) and deadlines while strictly enforcing Rule 39 (outside text is untrusted and cannot execute outward actions without owner confirmation).
  - **Dual-Phase Operator Cadence (`service.Briefer` & `domain.BuildBrief`)**: Pushes morning agenda briefings and evening loop closures at local configured hours, aggregating overnight scraper discoveries, pending approvals, and overdue follow-ups.
  - **Autonomous Opportunity Staging (`service.OpportunityPipeline`)**: Automatically scores scraped job postings; matches Tier A leads against `AJ_resume_context.md`, crafts tailored highlights, and stages `APPLY_JOB` approvals for 1-tap dispatch.
  - **Adaptive Outreach Follow-Up Watchdog (`service.OutreachWatchdog`)**: Sweeps due outreach targets (`status = 'sent' AND next_followup_at <= NOW()`), generates personalized follow-up notes, and stages them in `drafted` for 1-tap review.

### Epoch 15: Proactive Runtime Operator (JARVIS Evolution) (2026-11-19)
- **Goal**: Bridge the real runtime gaps to transition Griffin from passive assistant foundations into an active, vigilant personal operator ("JARVIS").
- **Delivered Capabilities**:
  - **Real Inbox Intelligence (`service.GmailSyncer`, `repository.InboxRepository`, `migrations/000014_inbox_and_discovery`)**: Incremental Gmail synchronization, thread context reconstruction, recruiter correspondence detection, and Codility/HackerRank assessment deadline extraction into the daily agenda.
  - **Independent Job Discovery (`service.JobDiscoveryService`)**: Automated discovery across verified company ATS boards (Greenhouse, Lever, Ashby) and authorized feeds. New postings are deduplicated, verified against the candidate profile, and passed to the `OpportunityPipeline` without fake feeds or invented listings.
  - **Real Profile-Grounded Application Execution (`service.ApplicationExecutor`, `domain.EvaluateStandingPolicy`)**: Automatically tailors resume bullet points and cover notes using verified projects (ComputeHive, EchoTales, Griffin, SGLang). Enforces a strict standing authorization policy: auto-stages standard biographical and portfolio applications, while immediately halting and escalating to 1-tap confirmation upon encountering legal declarations (arbitration, NDA, non-compete) or sensitive questions (disability, EEOC, sponsorship).
  - **Durable Serverless Operations (`handlers.SchedulerHandler`, `service.AttentionEngine`)**: Scheduler-triggered briefings and outreach follow-up sweeps driven by PostgreSQL state and AWS EventBridge/cron ticks without requiring an active 24/7 EC2 runner. Routes inbound alerts across attention tiers (`CRITICAL_INTERRUPT`, `HIGH_PRIORITY_BRIEF`, `PASSIVE_INFO`).
  - **JARVIS-Quality Neural Voice & Interruption (`service.TTSService`, `handlers.TTSHandler`, Android `Speaker`)**: Provider-based neural TTS with auditioned masculine personas (`en-GB-RyanNeural`, `en-US-GuyNeural`, `en-US-ChristopherNeural`), sub-10ms SHA-256 audio caching, Bluetooth earbud and speaker routing, and immediate priority audio interruption for critical alerts.
- **Verification**: Verified end-to-end with automated test scenarios in `tests/epoch15_scenarios_test.go` (`TestScenario1_RecruiterAssessmentEndToEnd`, `TestScenario2_JobDiscoveryAndApplicationPolicyEndToEnd`, `TestScenario3_AttentionInterruptionAndNeuralVoiceEndToEnd`) and Android JVM test suite.

### Griffin v2 RFC (Phases 0–3)
- **Phase 0 (External Brain Fallback Chain)**: `jj_brain` host capability, `host_not_before` routing, worker tool proxy (`POST /api/v1/workers/agent/tools/{name}`), and `agy` JJTurn mode with native shell disabled.
- **Phase 1 (Safety Gate, Approvals, Outreach)**: Deterministic System-1 safety gate, adaptive `permission_memory` auto-rules, digest-bound email attachments, one-shot outreach drafters, and approvals keyboard hotkeys + sentence diff UI.
- **Phase 2 (System-1 Router/Scorer, Worktrees, Roadblocks, Inbound Triage)**: Local TF-IDF/linear System-1 router & completion scorer, scorecard long-poll stream, git worktree sandboxes (`push_worktree`), `BLOCKED_AWAITING_INPUT` roadblocks + dialog, and 5-class inbound email triage with IST deadlines.
- **Phase 3 (Workforce Board, Streaming, Mobile, Memory Triad, Knowledge, Ollama)**:
  - Batched `task_events` ingest with secret redaction and <=20s long-poll streaming.
  - 5-column Workforce Kanban (`/workforce`) and `LiveConsole` drawer.
  - Android notification actions (`ApprovalActionReceiver`, `RemoteInput` reply, roadblock options) and `VoiceApproval` with 8s timeout.
  - Versioned `SOUL.md` / `USER.md` / `MEMORY.md` triad with `agent_memory` sync, brain turn injection, and `/memory` editor/diff UI.
  - Pure Go SQLite FTS5 `knowledge.db` (`internal/hostknowledge`) + `knowledge_search` tool (excluding vault/secrets).
  - Ollama `local_llm` tier with schema validation and `task_usage` telemetry + Engines dashboard card.



## 2026-12-09 — Pipeline audit

Production task outputs exposed stale listing data, completed runs with missing sources, and a separate failure on the built-in brief path that surfaced archived tasks. The repository now omits archived task activity from summaries. The [audit](docs/pipeline-audit.md) records the production evidence and Bedrock estimate.

### December 9, 2026 — Local claim accounting and first outcome pilots

A read-only inventory at 17:29 UTC found 537 tasks and 146 attempts. Of those attempts, 113 still had running status on terminal tasks. A second inventory at 18:00 UTC also found 113. The exact-row fingerprint allows the repair to reject a changed review set. A populated synthetic migration-27 database exercises the upgrade and repair separately.

The checkout now binds upgraded host and in-process worker claims to attempt rows, registers deterministic tools without Gemini credentials, and records a waiting reason for due inline agent jobs when their provider is unavailable. Android can report a Spotify launch intent. The scheduler can collect morning brief evidence under a separate shadow occurrence key. The production database, device receipt, seven real mornings and delivery cutover remain release gates.

After approval for an encrypted local backup, the production dump restored into isolated local PostgreSQL. A fresh production report and the restored report matched through all 27 migration checksums and the exact repair candidate fingerprint. The candidate set had grown from 113 to 114, demonstrating why the repair must be bound to a fresh review rather than a remembered count. Migrations 28–32 then applied to populated staging, and the guarded repair recorded 114 unknown outcomes without inventing provider, usage or completion times. Local PostgreSQL lacked Supabase Vault, so the rehearsal omitted that extension and its data while the encrypted full backup retained it. The decrypted staging cluster and WAL were removed after verification.

### December 10, 2026 — First production outcome release

The owner's deployment instruction opened the production change window. The exact candidate fingerprint stayed stable after migrations 28–32, so the guarded repair marked the 114 historical stale attempts as unknown and wrote one audit event per attempt. The API Lambda and EC2 worker were then deployed from the tested release commit, with backend health checks passing. This establishes the database and binary rollout; it does not establish the phone launch receipt, seven live morning briefs, or real source freshness. Those require separate observed runs.

### December 10, 2026 — Close an implicit listing write path

Review after deployment found that the server still converted a completed task's `linkedin_rows` output into a shared listing scan. That bypassed the source-specific sync boundary even though other tracker paths had been tightened. The callback was removed; dedicated sync and opportunity scan code still ingests verified records. A read-only SSM check found the deployed worker service active, its binary present, and AGY CLI version 1.5.27. Authentication and an actual hosted coding run are not yet proven.

The fix then shipped in Lambda version 81 and the worker. Both backend health checks and Vercel completed successfully. Authenticated owner flows, a device receipt, and source freshness still require observed acceptance runs.

### December 10, 2026 — Quota is a wait state, not task failure

The worker's AGY CLI 1.5.27 could list models, but a synthetic, tool-free prompt failed with `RESOURCE_EXHAUSTED` and a stated individual reset of about 76 hours. The old parser recognized “quota exceeded” but not this response. It would treat the run as a generic failure and could exhaust the task's retry budget. The adapter and worker now classify the actual response, suppress repeat CLI calls during its reset window, and defer the task in PostgreSQL without consuming a retry. Local integration tests verify the task, attempt and event state. A successful hosted inference or coding run remains unproven until quota resets.

The quota-aware path shipped in Lambda version 82 and the worker; both backend health checks and Vercel succeeded. The account's quota remained exhausted at the last observed inference attempt, so rollout health does not certify model availability.

### December 10, 2026 — Named Spotify voice requests

The owner confirmed voice opening Spotify worked but named-song playback failed. Android had a local open-app command and generic media keys, with no named-song command. Added a typed parser route and Spotify play-from-search intent with honest spoken feedback. This path requires an updated Android APK; AWS and Vercel releases cannot update the installed phone app.

### December 10, 2026 — Remove the dependency release crash gap

Task completion previously committed before the service unblocked dependent tasks. A crash could leave a completed parent with a waiting child. Moved release and its audit event into the repository completion transaction. Repeated concurrent-parent tests verify one child release, and an injected event failure verifies rollback of both parent completion and child release. This closes the dependency portion of the durable-effects milestone; chat publication, proposals and recurring follow-ups remain separate work.

### December 10, 2026 — Recurring completion survives process loss

Recurring tasks previously created their next occurrence after completion committed, leaving a crash gap and allowing duplicate follow-ups if callbacks repeated. Successful completion now saves the successor in the same transaction, using a stable ID per preceding occurrence. Tests exercise direct repository completion without callbacks, repeated scheduling, and rollback on a rejected successor insert.

The dependency and successful-completion recurrence guarantees deployed from `b4d8c39` to Lambda version 83 and the worker, with passing full Go checks and backend health checks. Release evidence is in [the pipeline audit](docs/pipeline-audit.md#durable-dependency-and-recurrence-release).

### December 10, 2026 — Successful job replies survive process loss

Background jobs had deterministic result IDs but appended their reply only after completion committed. The repository now inserts the reply before committing successful completion and verifies the conversation owner. Integration tests directly complete the task without service callbacks, reject a different owner and inject a turn write failure to verify rollback. Failed-job notices and interactive JJ publication remain outstanding.

The successful background-job publication guarantee shipped in `0e63aca`, Lambda version 84 and the EC2 worker, after passing full Go and backend health checks. See [release evidence](docs/pipeline-audit.md#atomic-successful-background-job-publication).

### December 10, 2026 — Terminal failures and proposal replay

Extended atomic job publication to terminal failure notices and tested that intermediate retries stay quiet. Proposal creation needed a different approach because it performs policy checks and creates several approvals. Completion now records an intent in the existing operation ledger; the scheduler resumes it after a crash. Stable proposal and approval IDs let replay recover after a partial write without recreating already decided proposals. Integration tests inject failure on the second proposal, retry the operation, and replay after cancellation to verify two proposals remain two.

### December 10, 2026 — Inference budget foundation

Added a persistent reservation ledger and provider-neutral gateway before connecting Bedrock. Twenty concurrent $1 reservations admitted fifteen; unknown usage kept its hold; settlement was idempotent and could release unused funds. Recorded overages blocked subsequent reservations. A real tenant-role test confirmed owner isolation. A synthetic gateway test proved the provider is not invoked when the budget is full or the invocation ID was already reserved. No real model calls were made, and existing paid call sites have not moved to this gateway yet.

### December 10, 2026 — Shared chat-store owner check

A synthetic regression demonstrated that a privileged chat-store caller could append a turn bearing one user ID to another user’s conversation. RLS on agent_turns checked the turn owner but did not prove conversation ownership. The shared store now verifies and locks the destination conversation and rejects conflicting reply identities. The test failed before the fix and passed afterward.

### December 10, 2026 — Grounded interactive replies commit atomically

JJ grounding remains before completion, but the prepared chat turn now travels separately from model output into the task completion transaction. This removes the crash gap between a completed task and its visible reply. A targeted checkpoint deletion avoids overwriting another task’s newer conversation state. The real grounding/store integration test verifies reply publication, checkpoint preservation and rollback on injected turn-write failure. This change shipped with the migration-33 backend rollout.

### December 10, 2026 — Failed routines and manual resume

Extended cadence durability from successful completion to terminal failure. Replaying a previously failed occurrence revealed that blindly inserting its deterministic successor would abort a resumed completion. The repository now isolates duplicate insertion in a savepoint and verifies the existing successor belongs to the same owner and predecessor. The manual-resume integration test passed five isolated runs.

### December 10, 2026 — Bedrock adapter and CI boundary

Added an unconfigured Bedrock text adapter behind the reservation gateway. Synthetic HTTP tests compare count/inference payloads, enforce max output and medium effort, reject count denial and truncation, and verify a server failure produces one SDK inference attempt. The SDK normally retries; allowing that behind a single reservation could create ambiguous duplicate billing, so inference retries are disabled. The adapter shipped disabled; live profile access, matched token counting, typed tool calls and streaming remain unqualified.

### December 10, 2026 — Populated migration 33 rehearsal

After explicit owner approval, restored the encrypted pre-33 snapshot into an isolated local PostgreSQL instance, checked the 32-migration baseline, applied migration 33, and verified both new tables have forced RLS. Excluded only the unavailable Supabase Vault catalog entries from the local restore. The decrypted archive, database and WAL were removed. Production migration 33 and the disabled gateway/adapter then shipped in Lambda 86.

### December 10, 2026 — Expired routines keep their cadence

Lease expiry previously handled retry exhaustion but skipped the routine's next occurrence. The reaper now locks a bounded batch and commits expiry state, event history, terminal job notice, and deterministic cadence successor together. The follow-up reconciles the database trigger's provisional `TIMED_OUT`/`FAILED` attempt to `UNKNOWN`, retaining usage/provider fields and logging `ATTEMPT_RECONCILED`. Host/reaper tests and the full Go suite passed. These changes shipped in Lambda 87 and 88 respectively; API smoke and worker checksum/service checks passed.

The separate stale-device sweep also had an update-then-callback gap. It now locks bounded batches and persists `blocked/device_offline`, the status event, terminal notice, and cadence successor in one transaction. JJ plan reconciliation stays after commit and is idempotent. The path shipped in Lambda 89 after the full Go suite passed.

The read-only production audit found no morning shadow operation rows and the Lambda flag was unset. Enabled only `MORNING_BRIEF_SHADOW_ENABLED`, preserving the other function settings and using a RevisionId fence. The flag is confirmed after Lambda 89; the database was unreachable during the first post-enable observation check, so no production run is claimed yet.

The inference-boundary gate previously allowed any package to import the legacy Gemini client, despite documenting it as an exception. It now inventories the 23 existing production importers and rejects new ones. The gate's fixture and the repository check pass; moving those named callsites behind the budget gateway remains pending.

The morning shadow had no owner-facing inspection path. Added an authenticated, owner-scoped read-only API for the latest saved occurrence and a `/brief` page that displays its status, outcome, coverage, and section items. The page reports an empty state when no run has been recorded. It does not invoke the scheduler or send a notification. Frontend typecheck and lint plus `go build ./...` completed. Commit `a6bb70e` shipped to Lambda 90 and the worker; Vercel reported success. The page then gained up to seven saved occurrences so owners can inspect the shadow window. Commit `d7e75e0` shipped in Lambda 91 and the worker; Vercel reported success.

The priorities section was previously always unavailable. It now reads the owner's open critical and high-priority Griffin tasks, with honest partial coverage and a verified read time even when no matching tasks exist. Anything outside Griffin's task list remains unknown. This additive read uses the existing schema. Commit `e76f1fc` shipped in Lambda 92 and the worker; Vercel reported success.

Pending assessment entries now include their stored role alongside company and platform, with the existing deadline shown as due time. Mailbox coverage remains unknown. Commit `aeb6b57` shipped in Lambda 93 and the worker; Vercel reported success.

Worker finalization now binds the claim generation returned by dispatch into completion and failure requests. A stale or reassigned upgraded worker is rejected before engine hooks can publish replies, proposals, or other downstream effects; generation-zero workers remain compatible. Commit `d9f027a` shipped in Lambda 94 and the worker after two transient EC2 capacity retries; the final checksum/service check passed.

The Android parser now accepts polite wrappers around explicit Spotify playback requests, keeping them on the local zero-inference path. Source tests were added; the targeted Gradle run reached the wrapper but stopped before compilation on the local Android toolchain version (`26.0.2.1`). APK installation remains deferred.

The Spotify path now has a durable server-side counterpart: chat persists an owner-scoped phone-control task for an explicit song query, and Android's phone-control runner executes `spotify_play` using the existing media-search intent. A matching generation/query receipt is required before the task is marked verified. Go domain and handler tests pass. Release is intentionally held until the matching APK can ship with the backend route.
The system-status scheduler component now reads the latest durable scheduled-operation activity instead of remaining hard-coded unknown. It reports unknown when no activity exists, healthy activity within five minutes, and degraded stale activity. Focused handler tests pass; rollout remains coupled to the next safe backend release.

The Android Spotify action now retries through the resolver and Spotify search URI when a package-bound media-search intent is rejected. It still reports playback as unconfirmed, so no false success is claimed.
Task completion now writes a durable effect record in the same transaction as the terminal task transition. Workers lease, retry, and reclaim abandoned effects; submitted-application, alumni-message, and missing-posting tracker hooks are dispatched from that path and propagate storage failures. The new migration and worker integration are source-only pending database migration and integration verification.

Completion-effect acknowledgments and retries now require both the current lease generation and an unexpired lease, so a processor whose lease elapsed cannot finalize the record.
Browser cookie borrowing now validates DNS label boundaries and matches only the exact requested host and true subdomains, including Chrome's dot-prefixed cookie-key form.
System status now includes an owner-scoped aggregate for registered device liveness, using the host protocol's 45-second freshness window and excluding paused or revoked hosts.

System status now explicitly labels tool registry, coding executor, and connector sync health as unknown until those probes are instrumented, rather than omitting those roadmap components.

Settings now displays those components and the device aggregate from the status API; frontend typechecking passes.
Gmail sync now propagates persistence failures for messages, assessments, and inbound assessment events instead of returning a successful partial result.
Gmail assessment ingestion now uses the source message ID as a stable inbound-event key and stores the event plus linked assessment in one transaction. Both writes can be replayed without creating duplicate records, and the assessment retains its inbound-event link.
Sandbox commands can now apply explicit Linux CPU, memory, process, file-size, and descriptor limits. Requesting limits without `prlimit` fails closed; the caller still owns wall-clock deadlines and scratch cleanup.

The host sandbox self-test now runs with those bounded settings, so `griffin-host --check` exercises both bubblewrap isolation and the resource-limiter wrapper.
### December 10, 2026 — Completion effects can recognize successful tracker writes after a crash

Tracker completion hooks now persist the task's stable effect marker in the same Markdown object update as the status change. Replays short-circuit when that marker is present, and missing expected tracker rows return errors instead of false success. The dispatcher uses the task/output snapshot committed in the outbox, not mutable task fields loaded later. This closes the ordinary crash-after-write/before-ack replay gap; concurrent object updates still need compare-and-swap semantics. Migration 34 is not applied or deployed, so the path remains unverified against the live storage backend.

The task detail view now presents stored outcome and waiting-reason data next to current progress, with an explicit “External action unconfirmed” label for ambiguous effects. It does not claim evidence that the API does not yet provide.

Completion effects renew their two-minute lease every 30 seconds while an integration runs. Lost renewal cancels the handler context and prevents stale acknowledgment; context-aware integrations stop before a reclaimed processor can overlap them under ordinary operation.

The dispatcher now claims its bounded batch one row at a time, immediately before each handler call. This prevents later rows from expiring while earlier effects in a sequential batch are still running.

Gmail sync accepts a provider's next-history cursor and exposes the committed cursor through an owner-authenticated endpoint. Cursor advancement commits with message and assessment writes, so a failed batch cannot move the checkpoint past uncommitted records. The fetcher still needs history-expiry/backfill recovery, OAuth refresh/revocation, and a live account canary.

System status now reports the count of structurally validated tool definitions from the startup agent registry. It remains degraded until per-tool runtime probes are available, making model-independent registry construction visible without implying that every external capability is ready.

The agent now exposes `scan_linkedin_feed` as the direct action for an immediate voice or chat request to scroll LinkedIn. The recurring `schedule_linkedin_scan` tool is kept separate, so an immediate request need not create or modify a daily routine. Scans remain bounded, read-only, and gated by the host's LinkedIn browser permission. `go build ./internal/agent ./cmd/griffin-host` passes; an actual scan still depends on an online host with a signed-in LinkedIn session and the configured classifier key.

Clear LinkedIn scroll requests now route around the generic JJ brain handoff and model tool choice, invoking the scan tool deterministically even when inference is unavailable. The scan task inherits the API idempotency key. Informational, negated, and scheduled requests do not start an immediate scan. Host scrolling now remains enabled without Gemini; classification/extraction are reported unavailable and no candidates are returned. Laptop scan failures fall back to the phone within the time budget. Server, host, and migration command builds pass; the browser session still requires a live host canary.

The repository now sets completed LinkedIn scan task outcomes to `partial`, reflecting the bounded feed window even when the scroll itself completes.

Morning shadow source failures are now isolated per section instead of discarding the whole six-section observation. Each readable source records an observation timestamp; only authoritative coverage receives a verification timestamp. Unknown source coverage cannot be labeled confirmed empty, and all-source failure yields a blocked outcome. The `/brief` page explains the returned-empty versus confirmed-empty distinction. Go builds and the web typecheck pass; production observation remains pending.

The delivered brief now propagates inbound-event query, scan, and stored-link decoding failures so its durable send operation can retry. It can no longer turn a failed inbound read into a clean-looking empty agenda. No notification or production source query was exercised.

### December 10, 2026 — Bedrock chat connected behind the owner budget

JJ's function-calling model can now route through Bedrock Converse behind `BEDROCK_CHAT_ENABLED`. The adapter converts the existing typed tools, carries Bedrock tool-use IDs and signed reasoning blocks through follow-up rounds, and runs every inference through the $15 owner-month gateway. It counts Sonnet 5.5 inputs on Bedrock Mantle because that cross-region-only model does not have a matching regional foundation-model CountTokens target. Reservations commit in an independent RLS transaction before inference, and Bedrock failures do not silently fall back to the unbudgeted Gemini path. `go build` passes for the server, agent, adapter, and repository packages. The feature is still disabled: the shell has no AWS credentials (`aws sts get-caller-identity` returned `NoCredentials`), the Lambda role policy has not been attached, and no account canary was run.

The inference ledger now stores a successful provider response in the same transaction as actual-cost settlement. Repeating the stable invocation ID returns the stored result rather than sending another paid call. Unknown or failed responses remain non-replayable and retain their prior reservation semantics. Migration 37 is additive but not rehearsed or deployed.

A voice-path gap remained: `/api/v1/voice/turn` classified “scroll LinkedIn” as conversation before the direct JJ intent route could see it. The voice handler now recognizes the shared LinkedIn scan predicate and hands the request to JJ chat; it still performs no scan itself. The route builds successfully. The live host/browser scan remains unverified.

Bedrock deployment status was rechecked after the local provider wiring: the `griffin-bootstrap` AWS profile authenticates and the `griffin-api` Lambda still has `BEDROCK_CHAT_ENABLED` unset. Reading back the runtime role policy is denied. Production migration status remains unavailable because the Supabase endpoint resolves to IPv6 and the workspace has no IPv6 route. Do not describe Bedrock as live until the provider is deployed, required migrations are verified/applied, and a budgeted tool-call canary succeeds.

The LinkedIn scan now tolerates a missing internship extractor independently of the classifier. A host can still complete the bounded read-only scroll and return its report without panicking or inventing candidate rows; shared lists remain untouched.

Web chat retries during the active page visit now reuse the idempotency key assigned when the owner first submitted that turn. If the server created the task but its response was lost, retrying returns the existing task instead of queueing a duplicate action or LinkedIn scan. The key is not persisted across a page reload.

Chat retry identity now survives reloads. Migration 38 stores the idempotency key on each agent user turn; the history response restores it in the web turn model, and the direct agent route looks up an existing keyed task before invoking tools. This extends duplicate prevention to LinkedIn scans after a lost response and page refresh. The migration and code are local; production migration and runtime behavior remain pending.

The Bedrock provider is already wired to JJ's typed agent tools behind `BEDROCK_CHAT_ENABLED`, with per-call input counting, owner budget reservations, usage settlement, and no paid-provider fallback. A fresh read-only AWS check on 2026-12-10 found the API Lambda active with the flag unset. `GetFoundationModelAvailability` returned `agreementAvailability=NOT_AVAILABLE` and `entitlementAvailability=AVAILABLE` for Claude Sonnet 5.5. AWS documents first invocation of third-party models as implicitly accepting the provider EULA and potentially initiating subscription. No inference was attempted. The account owner must accept those terms before activation; migration/runtime-counter/IAM verification and a budgeted tool-call canary also remain gates. See ADR-197.

The LinkedIn laptop scroller no longer treats three unchanged empty page reads as a successful scan. Zero observed feed posts now return a distinct verification error; the host can fall back to the phone, and if neither executor sees the feed it fails visibly with a sign-in/layout recovery hint. Scans that did observe feed posts retain the bounded `partial` outcome. See ADR-198.

Task lists no longer need to transfer every task's input and output JSON on each poll. The backend supports compact task rows and stable keyset pages, the Tasks page loads 50 rows then fetches older ones only on request, and the dashboard loads 20 compact rows at a 30-second interval. Explicit task detail still fetches the full record, and “run again” loads its source payload only when selected. This is a code-path optimization; production latency and transfer reduction remain to be measured after deployment. See ADR-199.

Research history now loads eight compact summaries at a time, fetches full state only for the selected run, provides stable cursor-based older-run paging, and polls every 15 seconds instead of every four. Active selected-run evidence refresh remains enabled. Production latency and payload reduction still need measurement after deployment. See ADR-200.

The dashboard now uses an owner-scoped SQL count for pending approvals instead of fetching every approval's action payload just to show the badge. The approval review screen fetches 50 full-detail rows per page, refreshes every 30 seconds, and loads older rows on demand with a stable keyset cursor. Decisions remain fully actionable for loaded rows; production timing remains unmeasured. See ADR-201.

General Outreach now refreshes every 30 seconds instead of every eight, requests only 50 targets matching the selected status, and fetches older targets on demand with a stable `(updated_at,id)` cursor. Campaign summaries load status counts in one aggregate query instead of one query per campaign. CSV export and existing unpaged callers retain their previous complete-data behavior. Production latency still needs measurement. See ADR-202.

Task detail activity now starts with the newest 200 compact event summaries, fetches earlier events in bounded 200-row pages, and asks for only newer sequence numbers on active refresh. This replaces repeated downloads of the task's complete event history while retaining full-history API behavior for existing clients. Server build, frontend typecheck and `git diff --check` pass; production latency remains unmeasured. See ADR-203.

### December 11, 2026 — Bedrock switched to Nova 2 Lite

The owner's account cannot use Sonnet 5.5, so the Bedrock chat provider now targets `global.amazon.nova-2-lite-v1:0`. Nova 2 cannot count tokens, so reservations use a strict byte upper bound instead of the Mantle counter. Chat output remains capped at 1500 tokens per call. The change is local; the runtime role policy, migrations 34–38 and a budgeted canary are still needed before the flag is enabled. See ADR-204.

### December 11, 2026 — Migrations 34–38 applied; Nova 2 Lite canary passed

Production migrations 34–38 were rehearsed on a scratch PostgreSQL, checked against live data (zero duplicate assessment links for migration 35's unique index), and applied with the owner credential; status shows none pending. The inline policy `GriffinBedrockNova2LiteRuntime20261211` was attached to `griffin-api-lambda-role`. A capped tool-call canary through the real adapter returned a valid `get_time` call (920 input, 24 output tokens). It also showed that Nova adds its own tool-use prompt: the first byte-based input bound (310) was below actual usage (927) and would have made the gateway reject every tool call. The bound now adds a 4,000-token margin (4,278 vs 920 on the rerun). The Lambda still runs the pre-34 build with `BEDROCK_CHAT_ENABLED` unset, so Bedrock chat is not live; deploying also ships the uncoupled Spotify route. Integration suite against scratch PostgreSQL passes after updating three stale expectations (replayed settled inference, partial priorities, removed syncer field).

The API Lambda was deployed by the owner from commit `adfeff7` as version 95 (code SHA-256 `HenoJIEW3I2Bs2yMOSfSZNl+AuDGQmUo/8251u32HnE=`, previous `0sE8Bzmw45/232tCKT5g6HiNtyUdsXnuQM0r2vq7Hc8=`); the script's checksum and smoke checks passed (`/healthz` 200, status and chat 401 unauthenticated). Migrations 34–38 are live and match this build. `BEDROCK_CHAT_ENABLED` is still unset, the worker is still on the earlier build, and the Spotify route is now live without the matching APK, so playback requests end as unconfirmed.

The EC2 worker was replaced from commit `c606e33` (archive SHA-256 `27b2a2290460fde79cd2f7f1ce864e720b011609f23267173dd2e39e31385a3f`); the script's checksum check passed and the service reported `WORKER_OK` at 2026-12-10 19:28:20 UTC. Commits through `c606e33` are on `origin/master`. Bedrock chat remains off in production: the owner's `BEDROCK_CHAT_ENABLED` entry is in the local `.env`, which the deployed Lambda does not read, so the Lambda environment still lacks the flag and no metered chat canary has run.

`BEDROCK_CHAT_ENABLED=true` is now set on the `griffin-api` Lambda (Sonnet overrides removed, so the code defaults to global Nova 2 Lite); the configuration update completed and `/healthz` returns 200. No authenticated chat has been sent since, so the metered end-to-end canary is still pending: it needs one owner chat message, then a check that `inference_reservations` holds a settled Nova reservation. Separately, Lambda logs show `persist inbound event: invalid input syntax for type json (SQLSTATE 22P02)` at 19:18 and 19:25 UTC, which predates this change and is not yet diagnosed.

The first live chat after enabling Bedrock did not use Nova. By design (ADR-009) `/jj/messages` tries the Antigravity brain whenever the EC2 worker is warm, and the worker deploy had just started it; the turn failed because the hardcoded JJ model `gemini-3.8-flash-medium` is no longer offered by the CLI (`agy models` now lists `gemini-4-hydrogen-{low,medium,high,xhigh}`). Defaults are now `gemini-4-hydrogen-medium` (JJ turns) and `gemini-4-hydrogen-high` (agent jobs); the worker needs this build before chat works through Antigravity. Bedrock/Nova is the fallback when no brain is reachable, so its metered canary needs the worker stopped (it scales to zero after idle) or a chat that bypasses the brain.

The first Bedrock chat attempts on Lambda 96 returned 503 because `bedrock:InvokeModel` was denied on the Nova inference profile: the policy applied the `bedrock:InferenceProfileArn` condition to the profile resource itself, but that key only exists on the underlying foundation-model resource. The policy now has two statements (profile with no condition; foundation models only via that profile) and was re-applied to `griffin-api-lambda-role`. The two failed calls remain as `unknown` reservations (about $0.02 each) in the owner budget until reconciled.

Nova answered and settled two metered calls (about $0.004 each), proving IAM, the byte-bound counter and budget settlement. The chat still returned 503 because the follow-up tool round sends the model's earlier turn with Gemini's `model` role, which the Bedrock adapter rejected as a validation error. The adapter now maps `model` to `assistant`, with a regression test for a full tool round. Needs a Lambda deploy.
