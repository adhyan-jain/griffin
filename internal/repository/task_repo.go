package repository

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/griffin/core/internal/database"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/griffin/core/internal/domain"
)

// TaskFilter specifies criteria for listing tasks.
type TaskFilter struct {
	UserID        *uuid.UUID
	Status        *domain.TaskStatus
	ManagerDomain *string
	ParentID      *uuid.UUID
	// Archived lists only archived tasks; the default lists only tasks that are not archived. A list of one
	// task's subtasks (ParentID) is not filtered, so an archived task still shows its subtasks.
	Archived        bool
	Limit           int
	Offset          int
	Summary         bool
	BeforeCreatedAt *time.Time
	BeforeID        *uuid.UUID
}

// DependencyOutput is the result of a completed prerequisite task.
type DependencyOutput struct {
	Title  string
	Output json.RawMessage
}

// TaskRepository defines the persistence contract for Griffin tasks.
type TaskRepository interface {
	CreateHeldProposal(ctx context.Context, task *domain.Task, approval *domain.Approval) error
	CreateTask(ctx context.Context, task *domain.Task) (*domain.Task, error)
	GetTaskByID(ctx context.Context, id uuid.UUID) (*domain.Task, error)
	GetTaskByIDAndUser(ctx context.Context, id uuid.UUID, userID uuid.UUID) (*domain.Task, error)
	// GetTaskByIdempotencyKey returns the live (not CANCELLED/FAILED) task holding the key for the user.
	GetTaskByIdempotencyKey(ctx context.Context, userID uuid.UUID, key string) (*domain.Task, error)
	ListTasks(ctx context.Context, filter TaskFilter) ([]*domain.Task, error)
	UpdateTask(ctx context.Context, task *domain.Task) error
	ClaimNextTask(ctx context.Context, workerID string, leaseDuration time.Duration) (*domain.Task, error)
	RenewLease(ctx context.Context, taskID uuid.UUID, workerID string, leaseDuration time.Duration) error
	CompleteTask(ctx context.Context, taskID uuid.UUID, workerID string, output json.RawMessage) error
	FailTask(ctx context.Context, taskID uuid.UUID, workerID string, reason string, retryable bool, backoff time.Duration) error
	CancelTask(ctx context.Context, taskID uuid.UUID, reason string) error
	// ResumeTask re-queues a FAILED/CANCELLED standalone task (not part of a JJ plan) with a fresh retry budget.
	// Returns domain.ErrConflict when the task is in another state or belongs to a plan.
	ResumeTask(ctx context.Context, taskID uuid.UUID) error
	// DeleteTaskTree deletes a task and all of its subtasks, only when every one of them is terminal.
	// Returns domain.ErrConflict when the task or a subtask is still active (or does not exist).
	DeleteTaskTree(ctx context.Context, taskID uuid.UUID) error
	ReapExpiredLeases(ctx context.Context) (int64, error)

	AddDependency(ctx context.Context, taskID, dependsOnID uuid.UUID) error
	GetDependencies(ctx context.Context, taskID uuid.UUID) ([]uuid.UUID, error)
	CheckDependenciesCompleted(ctx context.Context, taskID uuid.UUID) (bool, error)
	GetDependencyOutputs(ctx context.Context, taskID uuid.UUID) ([]DependencyOutput, error)
	GetDependentTasks(ctx context.Context, prerequisiteTaskID uuid.UUID) ([]uuid.UUID, error)
	UnblockTaskIfEligible(ctx context.Context, taskID uuid.UUID) (bool, error)

	RecordEvent(ctx context.Context, event *domain.TaskEvent) error
	GetEvents(ctx context.Context, taskID uuid.UUID) ([]*domain.TaskEvent, error)
	InsertTaskEventsBatch(ctx context.Context, taskID uuid.UUID, events []domain.IngestEventItem) error
	GetEventsAfterSeq(ctx context.Context, taskID uuid.UUID, afterSeq int64, limit int) ([]*domain.TaskEvent, error)
	GetLatestEventsForTasks(ctx context.Context, taskIDs []uuid.UUID) (map[uuid.UUID]*domain.TaskEvent, error)

	RecordAttempt(ctx context.Context, attempt *domain.TaskAttempt) error
	GetAttempts(ctx context.Context, taskID uuid.UUID) ([]*domain.TaskAttempt, error)

	TransitionToApproval(ctx context.Context, taskID uuid.UUID, approval *domain.Approval) error
	CountRunnableTasks(ctx context.Context) (int64, error)

	// ClaimNextTaskForHost leases the next QUEUED task of userID that the host can do: every capability
	// the task declares in input_payload.requires must be in caps, and a task that declares none needs
	// the agent capability. Tasks of other users are never returned.
	ClaimNextTaskForHost(ctx context.Context, userID uuid.UUID, workerID string, caps []string, leaseDuration time.Duration, legacyReadOnly bool) (*domain.Task, error)
	// ListTasksNeedingHosts returns the user's waiting (QUEUED or RETRYING) tasks that declare requirements.
	ListTasksNeedingHosts(ctx context.Context, userID uuid.UUID, limit int) ([]*domain.Task, error)
	// ClaimTaskByID claims and leases a specific task by its ID if it is QUEUED or RETRYING.
	ClaimTaskByID(ctx context.Context, taskID uuid.UUID, workerID string, leaseDuration time.Duration) (*domain.Task, error)
	// ReleaseLeasedTask returns a running leased task back to QUEUED and clears its lease.
	ReleaseLeasedTask(ctx context.Context, taskID uuid.UUID, workerID string) (bool, error)
}

// PostgresTaskRepository implements TaskRepository on top of pgxpool.Pool.
type PostgresTaskRepository struct {
	pool database.Querier
}

// NewPostgresTaskRepository constructs a new PostgresTaskRepository.
func NewPostgresTaskRepository(pool database.Querier) *PostgresTaskRepository {
	return &PostgresTaskRepository{pool: pool}
}

func (r *PostgresTaskRepository) CreateTask(ctx context.Context, t *domain.Task) (*domain.Task, error) {
	if t.ID == uuid.Nil {
		t.ID = uuid.New()
	}
	now := time.Now().UTC()
	t.CreatedAt = now
	t.UpdatedAt = now

	if t.InputPayload == nil {
		t.InputPayload = json.RawMessage("{}")
	}

	query := `
		INSERT INTO tasks (
			id, user_id, workspace_id, parent_id, root_id, assigned_agent_id,
			manager_domain, title, goal, input_payload, output_payload,
			status, priority, idempotency_key, leased_by, lease_expires_at, retry_count, max_retries,
			scheduled_for, created_at, updated_at, deadline_at,waiting_reason
		) VALUES (
			$1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21, $22, $23
		) RETURNING 
			id, user_id, workspace_id, parent_id, root_id, assigned_agent_id,
			manager_domain, title, goal, input_payload, output_payload,
			status, priority, idempotency_key, leased_by, lease_expires_at,
			retry_count, max_retries, failure_reason, scheduled_for, started_at, completed_at,
			created_at, updated_at, claim_generation, active_attempt_id, deadline_at, outcome, waiting_reason
	`

	row := r.pool.QueryRow(ctx, query,
		t.ID, t.UserID, t.WorkspaceID, t.ParentID, t.RootID, t.AssignedAgentID,
		t.ManagerDomain, t.Title, t.Goal, t.InputPayload, t.OutputPayload,
		t.Status, t.Priority, t.IdempotencyKey, t.LeasedBy, t.LeaseExpiresAt, t.RetryCount, t.MaxRetries,
		t.ScheduledFor, t.CreatedAt, t.UpdatedAt, t.DeadlineAt, t.WaitingReason,
	)

	created, err := scanTask(row)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" { // unique violation (idempotency key)
			return nil, domain.ErrIdempotentConflict
		}
		return nil, fmt.Errorf("insert task: %w", err)
	}

	return created, nil
}

// CreateHeldProposal makes a proposal, its prerequisite and the approval visible together.
func (r *PostgresTaskRepository) CreateHeldProposal(ctx context.Context, task *domain.Task, approval *domain.Approval) error {
	if task.ParentID == nil || task.Status != domain.TaskStatusAwaitingApproval || approval.TaskID != task.ID || approval.UserID != task.UserID {
		return domain.ErrValidation
	}
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	tasks := NewPostgresTaskRepository(tx)
	if _, err = tasks.CreateTask(ctx, task); err != nil {
		return err
	}
	if err = tasks.AddDependency(ctx, task.ID, *task.ParentID); err != nil {
		return err
	}
	if err = NewPostgresApprovalRepository(tx).CreateApproval(ctx, approval); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (r *PostgresTaskRepository) GetTaskByID(ctx context.Context, id uuid.UUID) (*domain.Task, error) {
	query := `
		SELECT 
			id, user_id, workspace_id, parent_id, root_id, assigned_agent_id,
			manager_domain, title, goal, input_payload, output_payload,
			status, priority, idempotency_key, leased_by, lease_expires_at,
			retry_count, max_retries, failure_reason, scheduled_for, started_at, completed_at,
			created_at, updated_at, claim_generation, active_attempt_id, deadline_at, outcome, waiting_reason
		FROM tasks
		WHERE id = $1
	`
	row := r.pool.QueryRow(ctx, query, id)
	t, err := scanTask(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrNotFound
		}
		return nil, fmt.Errorf("get task by id: %w", err)
	}
	return t, nil
}

func (r *PostgresTaskRepository) GetTaskByIdempotencyKey(ctx context.Context, userID uuid.UUID, key string) (*domain.Task, error) {
	query := `
		SELECT 
			id, user_id, workspace_id, parent_id, root_id, assigned_agent_id,
			manager_domain, title, goal, input_payload, output_payload,
			status, priority, idempotency_key, leased_by, lease_expires_at,
			retry_count, max_retries, failure_reason, scheduled_for, started_at, completed_at,
			created_at, updated_at, claim_generation, active_attempt_id, deadline_at, outcome, waiting_reason
		FROM tasks
		WHERE user_id = $1 AND idempotency_key = $2 AND (status NOT IN ('CANCELLED','FAILED') OR input_payload->>'kind'='phone_app_launch') ORDER BY created_at DESC LIMIT 1
	`
	t, err := scanTask(r.pool.QueryRow(ctx, query, userID, key))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrNotFound
		}
		return nil, fmt.Errorf("get task by idempotency key: %w", err)
	}
	return t, nil
}

func (r *PostgresTaskRepository) GetTaskByIDAndUser(ctx context.Context, id uuid.UUID, userID uuid.UUID) (*domain.Task, error) {
	query := `
		SELECT 
			id, user_id, workspace_id, parent_id, root_id, assigned_agent_id,
			manager_domain, title, goal, input_payload, output_payload,
			status, priority, idempotency_key, leased_by, lease_expires_at,
			retry_count, max_retries, failure_reason, scheduled_for, started_at, completed_at,
			created_at, updated_at, claim_generation, active_attempt_id, deadline_at, outcome, waiting_reason
		FROM tasks
		WHERE id = $1 AND user_id = $2
	`
	row := r.pool.QueryRow(ctx, query, id, userID)
	t, err := scanTask(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrNotFound
		}
		return nil, fmt.Errorf("get task by id and user: %w", err)
	}
	return t, nil
}

func (r *PostgresTaskRepository) ListTasks(ctx context.Context, filter TaskFilter) ([]*domain.Task, error) {
	query := `
		SELECT 
			id, user_id, workspace_id, parent_id, root_id, assigned_agent_id,
			manager_domain, title, goal,
			CASE WHEN $8::boolean THEN jsonb_strip_nulls(jsonb_build_object(
				'kind',input_payload->'kind','cadence',input_payload->'cadence',
				'risk',input_payload->'risk','risk_tier',input_payload->'risk_tier','effect',input_payload->'effect',
				'requires_approval',input_payload->'requires_approval','draft_only',input_payload->'draft_only',
				'requires_hands',input_payload->'requires_hands')) ELSE input_payload END,
			CASE WHEN $8::boolean THEN NULL::jsonb ELSE output_payload END,
			status, priority, idempotency_key, leased_by, lease_expires_at,
			retry_count, max_retries, failure_reason, scheduled_for, started_at, completed_at,
			created_at, updated_at, claim_generation, active_attempt_id, deadline_at, outcome, waiting_reason
		FROM tasks
		WHERE ($1::uuid IS NULL OR user_id = $1)
		  AND ($2::task_status IS NULL OR status = $2)
		  AND ($3::varchar IS NULL OR manager_domain = $3)
		  AND ($4::uuid IS NULL OR parent_id = $4)
		  AND ($4::uuid IS NOT NULL OR (archived_at IS NOT NULL) = $7::boolean)
		  AND ($9::timestamptz IS NULL OR (created_at,id) < ($9::timestamptz,$10::uuid))
		ORDER BY created_at DESC, id DESC
		LIMIT $5 OFFSET $6
	`
	limit := filter.Limit
	if limit <= 0 {
		limit = 50
	}

	rows, err := r.pool.Query(ctx, query, filter.UserID, filter.Status, filter.ManagerDomain, filter.ParentID, limit, filter.Offset, filter.Archived, filter.Summary, filter.BeforeCreatedAt, filter.BeforeID)
	if err != nil {
		return nil, fmt.Errorf("list tasks query: %w", err)
	}
	defer rows.Close()

	var tasks []*domain.Task
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, fmt.Errorf("scan task in list: %w", err)
		}
		tasks = append(tasks, t)
	}

	return tasks, nil
}

func (r *PostgresTaskRepository) UpdateTask(ctx context.Context, t *domain.Task) error {
	t.UpdatedAt = time.Now().UTC()
	query := `
		UPDATE tasks
		SET 
			status = $2,
			output_payload = $3,
			leased_by = $4,
			lease_expires_at = $5,
			retry_count = $6,
			failure_reason = $7,
			scheduled_for = $8,
			started_at = $9,
			completed_at = $10,
			updated_at = $11
		WHERE id = $1 AND ($12::bigint IS NULL OR (claim_generation=$12 AND status='RUNNING' AND lease_expires_at>clock_timestamp()))
	`
	cmd, err := r.pool.Exec(ctx, query,
		t.ID, t.Status, t.OutputPayload, t.LeasedBy, t.LeaseExpiresAt,
		t.RetryCount, t.FailureReason, t.ScheduledFor, t.StartedAt, t.CompletedAt,
		t.UpdatedAt, domain.TaskClaimGeneration(ctx, t.ID),
	)
	if err != nil {
		return fmt.Errorf("update task: %w", err)
	}
	if cmd.RowsAffected() == 0 {
		return domain.ErrNotFound
	}
	return nil
}

// requiresArraySQL is the task's declared `requires` as a JSONB array ('[]' when absent or malformed).
func requiresArraySQL(alias string) string {
	return `(CASE WHEN jsonb_typeof(` + alias + `input_payload->'requires') = 'array' THEN ` + alias + `input_payload->'requires' ELSE '[]'::jsonb END)`
}

// needsHandsSQL is true for a task that declares at least one required capability. The cloud runner
// never claims such a task: it has no tools, so it would answer from memory instead of doing the work.
func needsHandsSQL(alias string) string {
	return `jsonb_array_length(` + requiresArraySQL(alias) + `) > 0`
}

// notAgentJobSQL is true for a task that is not a long agent job: those run in the scheduler tick, so no runner or
// host claims them and they never count as runnable work for EC2.
func notAgentJobSQL(alias string) string {
	return `left(` + alias + `title, ` + strconv.Itoa(len(domain.AgentJobTitlePrefix)) + `) <> '` + domain.AgentJobTitlePrefix + `'`
}

// agentJobBrainSQL is true for an agent job that requires jj_brain so it can run on the brain.
func agentJobBrainSQL(alias string) string {
	return `(` + alias + `input_payload->'requires' ? '` + domain.HostCapJJBrain + `')`
}

// hostCanDoSQL is true when every declared capability is in the $capsParam text[] and, for a task that
// declares none, the agent capability is present.
func hostCanDoSQL(alias, capsParam string) string {
	return `(NOT EXISTS (SELECT 1 FROM jsonb_array_elements_text(` + requiresArraySQL(alias) + `) AS req(cap) WHERE NOT (req.cap = ANY(` + capsParam + `::text[]))) ` +
		`AND (` + needsHandsSQL(alias) + ` OR 'agent' = ANY(` + capsParam + `::text[])))`
}

func (r *PostgresTaskRepository) ClaimNextTask(ctx context.Context, workerID string, leaseDuration time.Duration) (*domain.Task, error) {
	now := time.Now().UTC()
	leaseExpires := now.Add(leaseDuration)

	// Atomic claim using SELECT FOR UPDATE SKIP LOCKED
	query := `
		UPDATE tasks
		SET 
			status = 'RUNNING', claim_generation=claim_generation+($4::boolean)::integer,
			leased_by = $1,
			lease_expires_at = $2,
			started_at = COALESCE(started_at, $3),
			updated_at = $3
		WHERE id = (
			SELECT id
			FROM tasks
			WHERE status IN ('QUEUED', 'RETRYING')
			  AND (scheduled_for IS NULL OR scheduled_for <= $3)
			  AND (NOT (` + needsHandsSQL("") + `) OR input_payload->>'kind' = 'jj_turn' OR ` + agentJobBrainSQL("") + `)
			  AND (` + notAgentJobSQL("") + ` OR ` + agentJobBrainSQL("") + `)
			ORDER BY priority ASC, created_at ASC
			LIMIT 1
			FOR UPDATE SKIP LOCKED
		)
		RETURNING 
			id, user_id, workspace_id, parent_id, root_id, assigned_agent_id,
			manager_domain, title, goal, input_payload, output_payload,
			status, priority, idempotency_key, leased_by, lease_expires_at,
			retry_count, max_retries, failure_reason, scheduled_for, started_at, completed_at,
			created_at, updated_at, claim_generation, active_attempt_id, deadline_at, outcome, waiting_reason
	`

	row := r.pool.QueryRow(ctx, query, workerID, leaseExpires, now, domain.FencedDispatch(ctx))
	task, err := scanTask(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil // No task available to claim
		}
		return nil, fmt.Errorf("claim next task: %w", err)
	}

	return task, nil
}

func (r *PostgresTaskRepository) RenewLease(ctx context.Context, taskID uuid.UUID, workerID string, leaseDuration time.Duration) error {
	now := time.Now().UTC()
	leaseExpires := now.Add(leaseDuration)

	query := `
		UPDATE tasks
		SET lease_expires_at = LEAST($1::timestamptz,deadline_at), updated_at = $2
		WHERE id = $3 
		  AND leased_by = $4 AND lease_expires_at > clock_timestamp()
		  AND (($5::bigint IS NULL AND active_attempt_id IS NULL) OR claim_generation = $5) AND status = 'RUNNING'
	`
	cmd, err := r.pool.Exec(ctx, query, leaseExpires, now, taskID, workerID, domain.TaskClaimGeneration(ctx, taskID))
	if err != nil {
		return fmt.Errorf("renew lease: %w", err)
	}
	if cmd.RowsAffected() == 0 {
		return domain.ErrLeaseExpired
	}
	return nil
}

func (r *PostgresTaskRepository) CompleteTask(ctx context.Context, taskID uuid.UUID, workerID string, output json.RawMessage) error {
	return r.completeTask(ctx, taskID, workerID, output, nil)
}

func (r *PostgresTaskRepository) CompleteTaskWithPublication(ctx context.Context, taskID uuid.UUID, workerID string, output json.RawMessage, publication *domain.CompletionPublication) error {
	return r.completeTask(ctx, taskID, workerID, output, publication)
}

func (r *PostgresTaskRepository) completeTask(ctx context.Context, taskID uuid.UUID, workerID string, output json.RawMessage, publication *domain.CompletionPublication) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin completion: %w", err)
	}
	defer tx.Rollback(ctx)
	// Serialize parents that share a waiting child. A separate statement after
	// this lock sees previously committed parent completions under READ COMMITTED.
	rows, err := tx.Query(ctx, `SELECT t.id FROM tasks t
        WHERE t.id IN (SELECT task_id FROM task_dependencies WHERE depends_on_task_id=$1)
        ORDER BY t.id FOR UPDATE`, taskID)
	if err != nil {
		return fmt.Errorf("lock completion dependents: %w", err)
	}
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	now := time.Now().UTC()
	if output == nil {
		output = json.RawMessage("{}")
	}

	query := `
		WITH completed AS (UPDATE tasks
		SET 
			status = 'COMPLETED',
		    outcome=CASE WHEN input_payload->>'kind'='phone_app_launch' OR
		                      (input_payload->>'kind'='phone_control' AND input_payload->'phone_control'->>'action'='spotify_play')
		                 THEN 'verified'
		                 WHEN input_payload ? 'linkedin_scan' THEN 'partial'
		                 ELSE outcome END,
            waiting_reason=NULL,
			output_payload = $1,
			completed_at = $2,
			started_at = COALESCE(started_at, $2),
			leased_by = NULL,
			lease_expires_at = NULL,
			updated_at = $2
		WHERE id = $3 
		  AND ((leased_by = $4 AND lease_expires_at > clock_timestamp()) OR ($4 = 'JJ_ORCHESTRATOR' AND COALESCE(leased_by, 'JJ_ORCHESTRATOR') = 'JJ_ORCHESTRATOR'))
		  AND (($5::bigint IS NULL AND active_attempt_id IS NULL) OR claim_generation = $5) AND status IN ('RUNNING', 'VERIFYING')
          AND (input_payload->>'kind' IS DISTINCT FROM 'phone_app_launch' OR
               ($5 IS NOT NULL AND input_payload->>'target_worker'=$4 AND input_payload->>'package'='com.spotify.music'
                AND ($1::jsonb->'receipt') @> jsonb_build_object(
                    'intent_id',id,'claim_generation',claim_generation,'package',input_payload->>'package','state','intent_accepted')))
          AND (input_payload->>'kind' IS DISTINCT FROM 'phone_control' OR input_payload->'phone_control'->>'action' IS DISTINCT FROM 'spotify_play' OR
               ($1::jsonb->'receipt') @> jsonb_build_object('intent_id',id,'claim_generation',claim_generation,'query',input_payload->'phone_control'->>'query','state','play_requested'))
        RETURNING id,user_id,claim_generation)
        INSERT INTO task_events(task_id,user_id,event_type,message,metadata)
        SELECT id,user_id,'STATUS_CHANGE','Task execution completed successfully',
               jsonb_build_object('claim_generation',claim_generation,'worker_id',$4::text)
        FROM completed
    `
	cmd, err := tx.Exec(ctx, query, output, now, taskID, workerID, domain.TaskClaimGeneration(ctx, taskID))
	if err != nil {
		return fmt.Errorf("complete task: %w", err)
	}
	if cmd.RowsAffected() == 0 {
		return domain.ErrLeaseExpired
	}
	_, err = tx.Exec(ctx, `WITH released AS (
        UPDATE tasks child SET status='QUEUED', updated_at=now()
        WHERE child.status='WAITING_FOR_DEPENDENCY'
          AND EXISTS (SELECT 1 FROM task_dependencies d WHERE d.task_id=child.id AND d.depends_on_task_id=$1)
          AND NOT EXISTS (SELECT 1 FROM task_dependencies d JOIN tasks parent ON parent.id=d.depends_on_task_id
                          WHERE d.task_id=child.id AND parent.status <> 'COMPLETED')
        RETURNING child.id,child.user_id
    ) INSERT INTO task_events(task_id,user_id,event_type,message,metadata)
      SELECT id,user_id,'STATUS_CHANGE','Dependencies fulfilled; task transitioned to QUEUED',
             jsonb_build_object('completed_parent_id',$1::uuid) FROM released`, taskID)
	if err != nil {
		return fmt.Errorf("release completion dependents: %w", err)
	}
	completed, err := NewPostgresTaskRepository(tx).GetTaskByID(ctx, taskID)
	if err != nil {
		return err
	}
	// Queue only task families with a post-commit integration. Ordinary task
	// completions do not need permanent no-op outbox rows.
	_, _, isAlumniDM := domain.AlumniDMOf(completed.Title)
	submitCompany, _ := domain.SubmitOf(completed.InputPayload)
	needsCompletionEffect := isAlumniDM || submitCompany != "" ||
		(domain.IsApplyTask(completed.InputPayload) && domain.PostingNotFound(domain.OutputText(output)))
	if needsCompletionEffect {
		effectPayload, err := json.Marshal(map[string]any{
			"task_id": taskID, "user_id": completed.UserID, "title": completed.Title,
			"input": completed.InputPayload, "output": output,
		})
		if err != nil {
			return fmt.Errorf("encode completion effect: %w", err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO task_completion_effects
			(task_id,user_id,effect_key,effect_type,payload)
			VALUES($1,$2,'task_completed','task_completed',$3::jsonb)
			ON CONFLICT(task_id,effect_key) DO NOTHING`, taskID, completed.UserID, effectPayload); err != nil {
			return fmt.Errorf("record completion effect: %w", err)
		}
	}
	if publication != nil {
		if !domain.IsJJTurn(completed) || publication.ConversationID == uuid.Nil || publication.ID != uuid.NewSHA1(uuid.NameSpaceOID, []byte("jj-turn-result:"+taskID.String())) {
			return domain.ErrValidation
		}
		var actions []json.RawMessage
		if json.Unmarshal(publication.Actions, &actions) != nil {
			return domain.ErrValidation
		}
		var owner uuid.UUID
		if err := tx.QueryRow(ctx, `SELECT user_id FROM agent_conversations WHERE id=$1 FOR KEY SHARE`, publication.ConversationID).Scan(&owner); err != nil {
			return err
		}
		if owner != completed.UserID {
			return domain.ErrForbidden
		}
		if _, err := tx.Exec(ctx, `INSERT INTO agent_turns(id,conversation_id,user_id,role,text,actions)
          VALUES($1,$2,$3,'assistant',$4,$5) ON CONFLICT(id) DO NOTHING`, publication.ID, publication.ConversationID, owner, publication.Text, publication.Actions); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE agent_conversations SET working_set=working_set #- ARRAY['task_turns',$2],updated_at=now() WHERE id=$1 AND user_id=$3`, publication.ConversationID, taskID.String(), owner); err != nil {
			return err
		}
	}
	if err := NewPostgresTaskRepository(tx).publishJob(ctx, completed, domain.CompletedJobPublication(completed, output)); err != nil {
		return err
	}

	if domain.IsProposingTask(completed) && len(domain.ParseProposals(domain.OutputText(output))) > 0 {
		if _, err := tx.Exec(ctx, `INSERT INTO scheduled_operations(user_id,op_type,run_key,status,attempts,next_attempt_at)
		 VALUES($1,'completion_proposals',$2,'failed',0,now()) ON CONFLICT(user_id,op_type,run_key) DO NOTHING`, completed.UserID, completed.ID.String()); err != nil {
			return fmt.Errorf("queue proposal publication: %w", err)
		}
	}
	if next := domain.NextCadenceTask(completed, now); next != nil {
		if err := NewPostgresTaskRepository(tx).ensureCadenceSuccessor(ctx, completed, next); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func (r *PostgresTaskRepository) FailTask(ctx context.Context, taskID uuid.UUID, workerID string, reason string, retryable bool, backoff time.Duration) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	now := time.Now().UTC()

	var query string
	var args []any

	if retryable {
		scheduledFor := now.Add(backoff)
		query = `
			UPDATE tasks
			SET 
				status = CASE 
					WHEN retry_count + 1 < max_retries THEN 'RETRYING'::task_status 
					ELSE 'FAILED'::task_status 
				END,
				retry_count = retry_count + 1,
				failure_reason = $1,
				scheduled_for = CASE 
					WHEN retry_count + 1 < max_retries THEN $2::timestamptz 
					ELSE NULL 
				END,
				completed_at = CASE 
					WHEN retry_count + 1 >= max_retries THEN $3::timestamptz 
					ELSE NULL 
				END,
				leased_by = NULL,
				lease_expires_at = NULL,
				updated_at = $3::timestamptz
			WHERE id = $4 AND (($6::bigint IS NULL AND active_attempt_id IS NULL) OR claim_generation = $6) AND ((leased_by = $5 AND lease_expires_at > clock_timestamp()) OR ($5 = 'JJ_ORCHESTRATOR' AND COALESCE(leased_by, 'JJ_ORCHESTRATOR') = 'JJ_ORCHESTRATOR')) AND status IN ('RUNNING', 'VERIFYING')
		`
		args = []any{reason, scheduledFor, now, taskID, workerID, domain.TaskClaimGeneration(ctx, taskID)}
	} else {
		query = `
			UPDATE tasks
			SET 
				status = 'FAILED',
                outcome=CASE WHEN input_payload->>'kind'='phone_app_launch' THEN 'failed' ELSE outcome END,
				failure_reason = $1,
				completed_at = $2::timestamptz,
				leased_by = NULL,
				lease_expires_at = NULL,
				updated_at = $2::timestamptz
			WHERE id = $3 AND (($5::bigint IS NULL AND active_attempt_id IS NULL) OR claim_generation = $5) AND ((leased_by = $4 AND lease_expires_at > clock_timestamp()) OR ($4 = 'JJ_ORCHESTRATOR' AND COALESCE(leased_by, 'JJ_ORCHESTRATOR') = 'JJ_ORCHESTRATOR')) AND status IN ('RUNNING', 'VERIFYING')
		`
		args = []any{reason, now, taskID, workerID, domain.TaskClaimGeneration(ctx, taskID)}
	}

	cmd, err := tx.Exec(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("fail task: %w", err)
	}
	if cmd.RowsAffected() == 0 {
		return domain.ErrLeaseExpired
	}
	failed, err := NewPostgresTaskRepository(tx).GetTaskByID(ctx, taskID)
	if err != nil {
		return err
	}
	if failed.Status == domain.TaskStatusFailed {
		if err := NewPostgresTaskRepository(tx).publishJob(ctx, failed, domain.FailedJobPublication(failed, reason)); err != nil {
			return err
		}
		if next := domain.NextCadenceTask(failed, now); next != nil {
			if err := NewPostgresTaskRepository(tx).ensureCadenceSuccessor(ctx, failed, next); err != nil {
				return err
			}
		}
	}
	return tx.Commit(ctx)
}

func (r *PostgresTaskRepository) CancelTask(ctx context.Context, taskID uuid.UUID, reason string) error {
	now := time.Now().UTC()
	query := `
		UPDATE tasks
		SET 
			status = 'CANCELLED',
			failure_reason = $1,
			completed_at = COALESCE(completed_at, $2::timestamptz),
			leased_by = NULL,
			lease_expires_at = NULL,
			updated_at = $2
		WHERE id = $3 AND ($4::bigint IS NULL OR (status='RUNNING' AND claim_generation=$4 AND lease_expires_at>clock_timestamp())) AND status NOT IN ('COMPLETED', 'FAILED', 'CANCELLED')
	`
	cmd, err := r.pool.Exec(ctx, query, reason, now, taskID, domain.TaskClaimGeneration(ctx, taskID))
	if err != nil {
		return fmt.Errorf("cancel task: %w", err)
	}
	if cmd.RowsAffected() == 0 {
		return domain.ErrTaskAlreadyTerminal
	}
	return nil
}

func (r *PostgresTaskRepository) ResumeTask(ctx context.Context, taskID uuid.UUID) error {
	now := time.Now().UTC()
	query := `
		UPDATE tasks
		SET
			status = CASE WHEN EXISTS (
				SELECT 1 FROM task_dependencies td
				JOIN tasks dep ON dep.id = td.depends_on_task_id
				WHERE td.task_id = tasks.id AND dep.status != 'COMPLETED'
			) THEN 'WAITING_FOR_DEPENDENCY'::task_status ELSE 'QUEUED'::task_status END,
			retry_count = 0,
			failure_reason = NULL,
			scheduled_for = NULL,
			completed_at = NULL,
			leased_by = NULL,
			lease_expires_at = NULL,
			archived_at = NULL,
			updated_at = $2::timestamptz
		WHERE id = $1
		  AND status IN ('FAILED', 'CANCELLED')
		  AND parent_id IS NULL AND COALESCE(input_payload->>'kind','') <> 'phone_app_launch'
		  AND NOT EXISTS (SELECT 1 FROM orchestrations o WHERE o.root_task_id = tasks.id)
	`
	cmd, err := r.pool.Exec(ctx, query, taskID, now)
	if err != nil {
		return fmt.Errorf("resume task: %w", err)
	}
	if cmd.RowsAffected() == 0 {
		return fmt.Errorf("%w: only a failed or cancelled task that is not part of a JJ plan can be resumed", domain.ErrConflict)
	}
	return nil
}

func (r *PostgresTaskRepository) DeleteTaskTree(ctx context.Context, taskID uuid.UUID) error {
	// parent_id is ON DELETE SET NULL, so subtasks must be deleted explicitly with their parent.
	query := `
		WITH RECURSIVE tree AS (
			SELECT id FROM tasks WHERE id = $1
			UNION
			SELECT t.id FROM tasks t JOIN tree ON t.parent_id = tree.id
		)
		DELETE FROM tasks
		WHERE id IN (SELECT id FROM tree)
		  AND NOT EXISTS (
			SELECT 1 FROM tasks a
			WHERE a.id IN (SELECT id FROM tree) AND a.status NOT IN ('COMPLETED', 'FAILED', 'CANCELLED')
		  )
	`
	cmd, err := r.pool.Exec(ctx, query, taskID)
	if err != nil {
		return fmt.Errorf("delete task tree: %w", err)
	}
	if cmd.RowsAffected() == 0 {
		return fmt.Errorf("%w: the task or one of its subtasks is still active; cancel it first", domain.ErrConflict)
	}
	return nil
}

func (r *PostgresTaskRepository) ReapExpiredLeases(ctx context.Context) (int64, error) {
	now := time.Now().UTC()
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("begin lease reaper transaction: %w", err)
	}
	defer tx.Rollback(ctx)
	query := `
        WITH expired_intents AS (
            UPDATE tasks SET status='CANCELLED', outcome='blocked',waiting_reason='device_offline',
                failure_reason='Phone launch expired before dispatch', completed_at=$1, updated_at=$1
            WHERE status='QUEUED' AND input_payload->>'kind'='phone_app_launch' AND deadline_at <= $1
            RETURNING id,user_id
        )
		INSERT INTO task_events(task_id,user_id,event_type,message)
		SELECT id,user_id,'STATUS_CHANGE','Phone launch expired before dispatch' FROM expired_intents
	`
	if _, err := tx.Exec(ctx, query, now); err != nil {
		return 0, fmt.Errorf("expire queued device intents: %w", err)
	}
	rows, err := tx.Query(ctx, `SELECT id, user_id, workspace_id, parent_id, root_id, assigned_agent_id,
		manager_domain, title, goal, input_payload, output_payload, status, priority, idempotency_key,
		leased_by, lease_expires_at, retry_count, max_retries, failure_reason, scheduled_for, started_at,
		completed_at, created_at, updated_at, claim_generation, active_attempt_id, deadline_at, outcome, waiting_reason
		FROM tasks WHERE status='RUNNING' AND lease_expires_at < $1
		ORDER BY lease_expires_at, id LIMIT 100 FOR UPDATE SKIP LOCKED`, now)
	if err != nil {
		return 0, fmt.Errorf("select expired task leases: %w", err)
	}
	var expired []*domain.Task
	for rows.Next() {
		task, scanErr := scanTask(rows)
		if scanErr != nil {
			rows.Close()
			return 0, fmt.Errorf("scan expired task lease: %w", scanErr)
		}
		expired = append(expired, task)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, fmt.Errorf("read expired task leases: %w", err)
	}
	rows.Close()

	repo := NewPostgresTaskRepository(tx)
	for _, task := range expired {
		phoneLaunch := domain.PhoneLaunchOf(task) != nil
		reason := "lease expired without heartbeat"
		status := domain.TaskStatusRetrying
		if phoneLaunch {
			reason = "Device receipt missing after dispatch"
			status = domain.TaskStatusFailed
		} else if task.RetryCount+1 >= task.MaxRetries {
			status = domain.TaskStatusFailed
		}
		var completedAt any
		if status == domain.TaskStatusFailed {
			completedAt = now
		}
		updated, err := scanTask(tx.QueryRow(ctx, `UPDATE tasks SET status=$2::task_status,
			retry_count=retry_count+1, failure_reason=$3,
			outcome=CASE WHEN $4 THEN 'externally_unknown' ELSE outcome END,
			scheduled_for=$5, completed_at=$6, leased_by=NULL, lease_expires_at=NULL, updated_at=$5
			WHERE id=$1 AND status='RUNNING' RETURNING id, user_id, workspace_id, parent_id, root_id, assigned_agent_id,
			manager_domain, title, goal, input_payload, output_payload, status, priority, idempotency_key,
			leased_by, lease_expires_at, retry_count, max_retries, failure_reason, scheduled_for, started_at,
			completed_at, created_at, updated_at, claim_generation, active_attempt_id, deadline_at, outcome, waiting_reason`,
			task.ID, status, reason, phoneLaunch, now, completedAt))
		if err != nil {
			return 0, fmt.Errorf("mark expired task lease: %w", err)
		}
		if task.ActiveAttemptID != nil {
			previousAttemptStatus := "TIMED_OUT"
			if phoneLaunch {
				previousAttemptStatus = "FAILED"
			}
			attempt, err := tx.Exec(ctx, `UPDATE task_attempts SET status='UNKNOWN',
				error_message='lease expired without heartbeat; provider result and usage are unknown'
				WHERE id=$1 AND task_id=$2 AND status=$3`, *task.ActiveAttemptID, task.ID, previousAttemptStatus)
			if err != nil {
				return 0, fmt.Errorf("mark expired attempt outcome unknown: %w", err)
			}
			if attempt.RowsAffected() != 1 {
				return 0, fmt.Errorf("mark expired attempt outcome unknown: expected one %s attempt, updated %d", previousAttemptStatus, attempt.RowsAffected())
			}
			if _, err := tx.Exec(ctx, `INSERT INTO task_events(task_id,user_id,event_type,message,metadata)
				VALUES($1,$2,'ATTEMPT_RECONCILED','Expired attempt outcome and usage are unknown',
				jsonb_build_object('previous_status',$3::text,'status','UNKNOWN','claim_generation',$4::bigint,'attempt_id',$5::text,'usage_preserved',true))`,
				updated.ID, updated.UserID, previousAttemptStatus, task.ClaimGeneration, task.ActiveAttemptID.String()); err != nil {
				return 0, fmt.Errorf("record expired attempt reconciliation: %w", err)
			}
		}
		if _, err := tx.Exec(ctx, `INSERT INTO task_events(task_id,user_id,event_type,message,metadata)
			VALUES($1,$2,'STATUS_CHANGE',$3,jsonb_build_object('previous_status','RUNNING','new_status',$4::text))`,
			updated.ID, updated.UserID, reason, status); err != nil {
			return 0, fmt.Errorf("record expired task lease: %w", err)
		}
		if status == domain.TaskStatusFailed {
			if err := repo.publishJob(ctx, updated, domain.FailedJobPublication(updated, reason)); err != nil {
				return 0, fmt.Errorf("publish expired task failure: %w", err)
			}
			if next := domain.NextCadenceTask(updated, now); next != nil {
				if err := repo.ensureCadenceSuccessor(ctx, updated, next); err != nil {
					return 0, fmt.Errorf("persist expired cadence successor: %w", err)
				}
			}
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("commit lease reaper transaction: %w", err)
	}
	return int64(len(expired)), nil
}

func (r *PostgresTaskRepository) AddDependency(ctx context.Context, taskID, dependsOnID uuid.UUID) error {
	query := `
		INSERT INTO task_dependencies (task_id, depends_on_task_id)
		VALUES ($1, $2)
		ON CONFLICT DO NOTHING
	`
	_, err := r.pool.Exec(ctx, query, taskID, dependsOnID)
	if err != nil {
		return fmt.Errorf("add dependency: %w", err)
	}
	return nil
}

func (r *PostgresTaskRepository) GetDependencies(ctx context.Context, taskID uuid.UUID) ([]uuid.UUID, error) {
	query := `
		SELECT depends_on_task_id
		FROM task_dependencies
		WHERE task_id = $1
	`
	rows, err := r.pool.Query(ctx, query, taskID)
	if err != nil {
		return nil, fmt.Errorf("get dependencies: %w", err)
	}
	defer rows.Close()

	var deps []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		deps = append(deps, id)
	}
	return deps, nil
}

// GetDependencyOutputs returns the title and output of each COMPLETED prerequisite of a task,
// oldest first.
func (r *PostgresTaskRepository) GetDependencyOutputs(ctx context.Context, taskID uuid.UUID) ([]DependencyOutput, error) {
	query := `
		SELECT parent.title, parent.output_payload
		FROM task_dependencies td
		JOIN tasks parent ON parent.id = td.depends_on_task_id
		WHERE td.task_id = $1 AND parent.status = 'COMPLETED'
		ORDER BY parent.created_at, parent.id
	`
	rows, err := r.pool.Query(ctx, query, taskID)
	if err != nil {
		return nil, fmt.Errorf("get dependency outputs: %w", err)
	}
	defer rows.Close()

	var outs []DependencyOutput
	for rows.Next() {
		var d DependencyOutput
		var payload []byte
		if err := rows.Scan(&d.Title, &payload); err != nil {
			return nil, fmt.Errorf("scan dependency output: %w", err)
		}
		d.Output = json.RawMessage(payload)
		outs = append(outs, d)
	}
	return outs, rows.Err()
}

func (r *PostgresTaskRepository) CheckDependenciesCompleted(ctx context.Context, taskID uuid.UUID) (bool, error) {
	query := `
		SELECT COUNT(*)
		FROM task_dependencies td
		JOIN tasks parent ON parent.id = td.depends_on_task_id
		WHERE td.task_id = $1 AND parent.status != 'COMPLETED'
	`
	var uncompletedCount int
	if err := r.pool.QueryRow(ctx, query, taskID).Scan(&uncompletedCount); err != nil {
		return false, fmt.Errorf("check dependencies completed: %w", err)
	}
	return uncompletedCount == 0, nil
}

func (r *PostgresTaskRepository) GetDependentTasks(ctx context.Context, prerequisiteTaskID uuid.UUID) ([]uuid.UUID, error) {
	query := `
		SELECT td.task_id
		FROM task_dependencies td
		JOIN tasks child ON child.id = td.task_id
		WHERE td.depends_on_task_id = $1
		  AND child.status = 'WAITING_FOR_DEPENDENCY'
	`
	rows, err := r.pool.Query(ctx, query, prerequisiteTaskID)
	if err != nil {
		return nil, fmt.Errorf("get dependent tasks: %w", err)
	}
	defer rows.Close()

	var tasks []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		tasks = append(tasks, id)
	}
	return tasks, nil
}

func (r *PostgresTaskRepository) UnblockTaskIfEligible(ctx context.Context, taskID uuid.UUID) (bool, error) {
	query := `
		UPDATE tasks
		SET status = 'QUEUED', updated_at = NOW()
		WHERE id = $1
		  AND status = 'WAITING_FOR_DEPENDENCY'
		  AND NOT EXISTS (
			  SELECT 1 
			  FROM task_dependencies td
			  JOIN tasks parent ON parent.id = td.depends_on_task_id
			  WHERE td.task_id = $1 AND parent.status != 'COMPLETED'
		  )
	`
	cmd, err := r.pool.Exec(ctx, query, taskID)
	if err != nil {
		return false, fmt.Errorf("unblock task if eligible: %w", err)
	}
	return cmd.RowsAffected() > 0, nil
}

func (r *PostgresTaskRepository) RecordEvent(ctx context.Context, e *domain.TaskEvent) error {
	now := time.Now().UTC()
	if e.Metadata == nil {
		e.Metadata = json.RawMessage("{}")
	}
	query := `
		INSERT INTO task_events (task_id, event_type, message, metadata, created_at)
		VALUES ($1, $2, $3, $4, $5)
		RETURNING id, created_at
	`
	return r.pool.QueryRow(ctx, query, e.TaskID, e.EventType, e.Message, e.Metadata, now).Scan(&e.ID, &e.CreatedAt)
}

func (r *PostgresTaskRepository) GetEvents(ctx context.Context, taskID uuid.UUID) ([]*domain.TaskEvent, error) {
	query := `
		SELECT id, seq, user_id, task_id, COALESCE(event_type, ''), COALESCE(kind, ''), COALESCE(message, ''), COALESCE(metadata, '{}'::jsonb), COALESCE(payload, '{}'::jsonb), created_at
		FROM task_events
		WHERE task_id = $1
		ORDER BY seq ASC, created_at ASC
	`
	rows, err := r.pool.Query(ctx, query, taskID)
	if err != nil {
		return nil, fmt.Errorf("get events: %w", err)
	}
	defer rows.Close()

	var events []*domain.TaskEvent
	for rows.Next() {
		var e domain.TaskEvent
		var metaRaw, payloadRaw []byte
		if err := rows.Scan(&e.ID, &e.Seq, &e.UserID, &e.TaskID, &e.EventType, &e.Kind, &e.Message, &metaRaw, &payloadRaw, &e.CreatedAt); err != nil {
			return nil, err
		}
		e.Metadata = metaRaw
		e.Payload = payloadRaw
		events = append(events, &e)
	}
	return events, rows.Err()
}

func (r *PostgresTaskRepository) InsertTaskEventsBatch(ctx context.Context, taskID uuid.UUID, events []domain.IngestEventItem) error {
	if len(events) == 0 {
		return nil
	}
	if len(events) > 200 {
		events = events[:200]
	}

	now := time.Now().UTC()
	var sb strings.Builder
	sb.WriteString("INSERT INTO task_events (task_id, kind, payload, event_type, message, created_at) VALUES ")
	args := make([]any, 0, len(events)*6)
	for i, ev := range events {
		if i > 0 {
			sb.WriteString(", ")
		}
		pBytes := ev.Payload
		if len(pBytes) == 0 {
			pBytes = []byte("{}")
		}
		pBytes = domain.RedactJSON(pBytes)
		idx := i * 6
		fmt.Fprintf(&sb, "($%d, $%d, $%d, $%d, $%d, $%d)", idx+1, idx+2, idx+3, idx+4, idx+5, idx+6)
		args = append(args, taskID, ev.Kind, pBytes, "STREAM", "", now)
	}

	_, err := r.pool.Exec(ctx, sb.String(), args...)
	if err != nil {
		return fmt.Errorf("insert task events batch: %w", err)
	}
	return nil
}

func (r *PostgresTaskRepository) GetEventsAfterSeq(ctx context.Context, taskID uuid.UUID, afterSeq int64, limit int) ([]*domain.TaskEvent, error) {
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	query := `
		SELECT id, seq, user_id, task_id, COALESCE(event_type, ''), COALESCE(kind, ''), COALESCE(message, ''), COALESCE(metadata, '{}'::jsonb), COALESCE(payload, '{}'::jsonb), created_at
		FROM task_events
		WHERE task_id = $1 AND seq > $2
		ORDER BY seq ASC
		LIMIT $3
	`
	rows, err := r.pool.Query(ctx, query, taskID, afterSeq, limit)
	if err != nil {
		return nil, fmt.Errorf("get events after seq: %w", err)
	}
	defer rows.Close()

	var events []*domain.TaskEvent
	for rows.Next() {
		var e domain.TaskEvent
		var metaRaw, payloadRaw []byte
		if err := rows.Scan(
			&e.ID,
			&e.Seq,
			&e.UserID,
			&e.TaskID,
			&e.EventType,
			&e.Kind,
			&e.Message,
			&metaRaw,
			&payloadRaw,
			&e.CreatedAt,
		); err != nil {
			return nil, err
		}
		e.Metadata = metaRaw
		e.Payload = payloadRaw
		events = append(events, &e)
	}
	return events, rows.Err()
}

// GetEventsBeforeSeq returns one page of older events in chronological order.
func (r *PostgresTaskRepository) GetEventsBeforeSeq(ctx context.Context, taskID uuid.UUID, beforeSeq int64, limit int) ([]*domain.TaskEvent, error) {
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	rows, err := r.pool.Query(ctx, `SELECT id, seq, user_id, task_id, COALESCE(event_type,''), COALESCE(kind,''), COALESCE(message,''), '{}'::jsonb, '{}'::jsonb, created_at
		FROM task_events WHERE task_id=$1 AND seq<$2 ORDER BY seq DESC LIMIT $3`, taskID, beforeSeq, limit)
	if err != nil {
		return nil, fmt.Errorf("get events before seq: %w", err)
	}
	defer rows.Close()
	events, err := scanTaskEvents(rows)
	if err != nil {
		return nil, err
	}
	for i, j := 0, len(events)-1; i < j; i, j = i+1, j-1 {
		events[i], events[j] = events[j], events[i]
	}
	return events, nil
}

// GetRecentEvents returns the newest bounded event page in chronological order.
func (r *PostgresTaskRepository) GetRecentEvents(ctx context.Context, taskID uuid.UUID, limit int) ([]*domain.TaskEvent, error) {
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	rows, err := r.pool.Query(ctx, `SELECT id, seq, user_id, task_id, COALESCE(event_type,''), COALESCE(kind,''), COALESCE(message,''), '{}'::jsonb, '{}'::jsonb, created_at
		FROM task_events WHERE task_id=$1 ORDER BY seq DESC LIMIT $2`, taskID, limit)
	if err != nil {
		return nil, fmt.Errorf("get recent events: %w", err)
	}
	defer rows.Close()
	events, err := scanTaskEvents(rows)
	if err != nil {
		return nil, err
	}
	for i, j := 0, len(events)-1; i < j; i, j = i+1, j-1 {
		events[i], events[j] = events[j], events[i]
	}
	return events, nil
}

func scanTaskEvents(rows pgx.Rows) ([]*domain.TaskEvent, error) {
	var events []*domain.TaskEvent
	for rows.Next() {
		var event domain.TaskEvent
		var metaRaw, payloadRaw []byte
		if err := rows.Scan(&event.ID, &event.Seq, &event.UserID, &event.TaskID, &event.EventType, &event.Kind, &event.Message, &metaRaw, &payloadRaw, &event.CreatedAt); err != nil {
			return nil, err
		}
		event.Metadata = metaRaw
		event.Payload = payloadRaw
		events = append(events, &event)
	}
	return events, rows.Err()
}

// GetLatestEventsForTasks returns the most recent TaskEvent (highest seq) for each given task ID.
func (r *PostgresTaskRepository) GetLatestEventsForTasks(ctx context.Context, taskIDs []uuid.UUID) (map[uuid.UUID]*domain.TaskEvent, error) {
	out := make(map[uuid.UUID]*domain.TaskEvent)
	if len(taskIDs) == 0 {
		return out, nil
	}
	idStrs := make([]string, len(taskIDs))
	for i, id := range taskIDs {
		idStrs[i] = id.String()
	}
	query := `
		SELECT DISTINCT ON (task_id)
			id, seq, user_id, task_id, COALESCE(event_type, ''), COALESCE(kind, ''), COALESCE(message, ''), COALESCE(metadata, '{}'::jsonb), COALESCE(payload, '{}'::jsonb), created_at
		FROM task_events
		WHERE task_id::text = ANY($1::text[])
		ORDER BY task_id, seq DESC, id DESC
	`
	rows, err := r.pool.Query(ctx, query, idStrs)
	if err != nil {
		return nil, fmt.Errorf("get latest events for tasks: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var e domain.TaskEvent
		var metaRaw, payloadRaw []byte
		if err := rows.Scan(
			&e.ID,
			&e.Seq,
			&e.UserID,
			&e.TaskID,
			&e.EventType,
			&e.Kind,
			&e.Message,
			&metaRaw,
			&payloadRaw,
			&e.CreatedAt,
		); err != nil {
			return nil, err
		}
		e.Metadata = metaRaw
		e.Payload = payloadRaw
		out[e.TaskID] = &e
	}
	return out, rows.Err()
}

func (r *PostgresTaskRepository) RecordAttempt(ctx context.Context, a *domain.TaskAttempt) error {
	if a.ID == uuid.Nil {
		a.ID = uuid.New()
	}
	now := time.Now().UTC()
	a.CreatedAt = now

	query := `
		INSERT INTO task_attempts (
			id, task_id, agent_id, worker_id, attempt_number, status,
			prompt_tokens, completion_tokens, duration_ms, error_message,
			started_at, completed_at, created_at,
			planned_provider, actual_provider, model, exit_code,
			termination_reason, fallback_reason, fallback_stage, usage
		) VALUES (
			$1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13,
			$14, $15, $16, $17, $18, $19, $20, $21
		) ON CONFLICT (id) DO UPDATE SET
			status = EXCLUDED.status,
			prompt_tokens = EXCLUDED.prompt_tokens,
			completion_tokens = EXCLUDED.completion_tokens,
			duration_ms = EXCLUDED.duration_ms,
			error_message = EXCLUDED.error_message,
			completed_at = EXCLUDED.completed_at,
			planned_provider = EXCLUDED.planned_provider,
			actual_provider = EXCLUDED.actual_provider,
			model = EXCLUDED.model,
			exit_code = EXCLUDED.exit_code,
			termination_reason = EXCLUDED.termination_reason,
			fallback_reason = EXCLUDED.fallback_reason,
			fallback_stage = EXCLUDED.fallback_stage,
			usage = EXCLUDED.usage
        WHERE task_attempts.task_id=EXCLUDED.task_id AND task_attempts.worker_id=EXCLUDED.worker_id
          AND (task_attempts.status=EXCLUDED.status OR ($22::bigint IS NULL AND task_attempts.status='RUNNING'))
    `
	_, err := r.pool.Exec(ctx, query,
		a.ID, a.TaskID, a.AgentID, a.WorkerID, a.AttemptNumber, a.Status,
		a.PromptTokens, a.CompletionTokens, a.DurationMs, a.ErrorMessage,
		a.StartedAt, a.CompletedAt, a.CreatedAt,
		a.PlannedProvider, a.ActualProvider, a.Model, a.ExitCode,
		a.TerminationReason, a.FallbackReason, a.FallbackStage, a.Usage, domain.TaskClaimGeneration(ctx, a.TaskID),
	)
	if err != nil {
		return fmt.Errorf("record attempt: %w", err)
	}
	return nil
}

func (r *PostgresTaskRepository) GetAttempts(ctx context.Context, taskID uuid.UUID) ([]*domain.TaskAttempt, error) {
	query := `
		SELECT 
			id, task_id, agent_id, worker_id, attempt_number, status,
			prompt_tokens, completion_tokens, duration_ms, error_message,
			started_at, completed_at, created_at,
			COALESCE(planned_provider,''), COALESCE(actual_provider,''), COALESCE(model,''), exit_code,
			termination_reason, fallback_reason, fallback_stage, usage
		FROM task_attempts
		WHERE task_id = $1
		ORDER BY attempt_number ASC
	`
	rows, err := r.pool.Query(ctx, query, taskID)
	if err != nil {
		return nil, fmt.Errorf("get attempts: %w", err)
	}
	defer rows.Close()

	var attempts []*domain.TaskAttempt
	for rows.Next() {
		var a domain.TaskAttempt
		if err := rows.Scan(
			&a.ID, &a.TaskID, &a.AgentID, &a.WorkerID, &a.AttemptNumber, &a.Status,
			&a.PromptTokens, &a.CompletionTokens, &a.DurationMs, &a.ErrorMessage,
			&a.StartedAt, &a.CompletedAt, &a.CreatedAt,
			&a.PlannedProvider, &a.ActualProvider, &a.Model, &a.ExitCode,
			&a.TerminationReason, &a.FallbackReason, &a.FallbackStage, &a.Usage,
		); err != nil {
			return nil, err
		}
		attempts = append(attempts, &a)
	}
	return attempts, nil
}

func (r *PostgresTaskRepository) TransitionToApproval(ctx context.Context, taskID uuid.UUID, app *domain.Approval) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin approval tx: %w", err)
	}
	defer func() {
		_ = tx.Rollback(ctx)
	}()

	now := time.Now().UTC()
	// 1. Update task to AWAITING_APPROVAL
	taskQuery := `
		UPDATE tasks
		SET status = 'AWAITING_APPROVAL', updated_at = $1
		WHERE id = $2 AND ($3::bigint IS NULL OR (claim_generation=$3 AND status='RUNNING' AND lease_expires_at > clock_timestamp()))
          AND status IN ('RUNNING', 'QUEUED', 'WAITING_FOR_DEPENDENCY')
	`
	cmd, err := tx.Exec(ctx, taskQuery, now, taskID, domain.TaskClaimGeneration(ctx, taskID))
	if err != nil {
		return fmt.Errorf("transition task to approval: %w", err)
	}
	if cmd.RowsAffected() == 0 {
		return domain.ErrInvalidTransition
	}

	// 2. Insert approval
	if app.ID == uuid.Nil {
		app.ID = uuid.New()
	}
	if len(app.ActionPayload) == 0 {
		app.ActionPayload = json.RawMessage("{}")
	}
	app.CreatedAt = now
	app.UpdatedAt = now
	app.Status = domain.ApprovalStatusPending

	approvalQuery := `
		INSERT INTO approvals (
			id, user_id, task_id, action_type, risk_level, summary,
			action_payload, status, expires_at, created_at, updated_at
		) VALUES (
			$1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11
		)
	`
	_, err = tx.Exec(ctx, approvalQuery,
		app.ID, app.UserID, app.TaskID, app.ActionType, app.RiskLevel, app.Summary,
		app.ActionPayload, app.Status, app.ExpiresAt, app.CreatedAt, app.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("insert approval: %w", err)
	}

	// 3. Log event
	eventQuery := `
		INSERT INTO task_events (task_id, event_type, message, metadata, created_at)
		VALUES ($1, 'STATUS_CHANGE', 'Task entered AWAITING_APPROVAL', $2, $3)
	`
	meta, _ := json.Marshal(map[string]any{"approval_id": app.ID, "risk_level": app.RiskLevel})
	if _, err := tx.Exec(ctx, eventQuery, taskID, string(meta), now); err != nil {
		return fmt.Errorf("log approval event: %w", err)
	}

	return tx.Commit(ctx)
}

// CountRunnableTasks returns the number of tasks that are currently runnable or in flight.
func (r *PostgresTaskRepository) CountRunnableTasks(ctx context.Context) (int64, error) {
	// Counts work the cloud runner can do. Work that needs a host's hands (declared `requires`) and work a
	// host is already running are excluded: neither should wake the runner or keep it awake.
	query := `
		SELECT COUNT(*)
		FROM tasks t
		WHERE (
		      (t.status IN ('RUNNING', 'ROUTED') AND t.leased_by IS DISTINCT FROM 'JJ_ORCHESTRATOR') -- orchestration roots are coordination-only; their children count themselves
		   OR (t.status = 'QUEUED' AND (t.scheduled_for IS NULL OR t.scheduled_for <= NOW()))
		   OR (t.status = 'WAITING_FOR_DEPENDENCY' AND NOT EXISTS (
		       SELECT 1 FROM task_dependencies td
		       JOIN tasks parent ON parent.id = td.depends_on_task_id
		       WHERE td.task_id = t.id AND parent.status != 'COMPLETED'
		   ))
		   OR (t.status = 'RETRYING' AND (t.scheduled_for IS NULL OR t.scheduled_for <= NOW()))
		) AND (NOT (` + needsHandsSQL("t.") + `) OR t.input_payload->>'kind' = 'jj_turn' OR ` + agentJobBrainSQL("t.") + `)
		  AND (` + notAgentJobSQL("t.") + ` OR ` + agentJobBrainSQL("t.") + `)
		  AND COALESCE(t.leased_by, '') NOT LIKE 'host:%'
	`
	var count int64
	err := r.pool.QueryRow(ctx, query).Scan(&count)
	if err != nil {
		return 0, fmt.Errorf("count runnable tasks: %w", err)
	}
	return count, nil
}

type scannable interface {
	Scan(dest ...any) error
}

func scanTask(s scannable) (*domain.Task, error) {
	var t domain.Task
	err := s.Scan(
		&t.ID, &t.UserID, &t.WorkspaceID, &t.ParentID, &t.RootID, &t.AssignedAgentID,
		&t.ManagerDomain, &t.Title, &t.Goal, &t.InputPayload, &t.OutputPayload,
		&t.Status, &t.Priority, &t.IdempotencyKey, &t.LeasedBy, &t.LeaseExpiresAt,
		&t.RetryCount, &t.MaxRetries, &t.FailureReason, &t.ScheduledFor, &t.StartedAt, &t.CompletedAt,
		&t.CreatedAt, &t.UpdatedAt, &t.ClaimGeneration, &t.ActiveAttemptID, &t.DeadlineAt, &t.Outcome, &t.WaitingReason,
	)
	if err != nil {
		return nil, err
	}
	return &t, nil
}

// CompactResult counts what CompactFinishedTasks removed or shortened.
type CompactResult struct {
	Events, Attempts, Trimmed int64
}

// TaskCompactor trims old finished tasks down to what is worth keeping.
type TaskCompactor interface {
	CompactFinishedTasks(ctx context.Context, olderThan time.Time, keepChars int) (CompactResult, error)
}

// CompactFinishedTasks keeps finished tasks lean once they are older than the cutoff: their activity
// and attempt history is removed, and a long answer is shortened to its first keepChars characters,
// but only when the full answer is kept as a file for that task. Title, goal, status, timestamps and
// any playbook (a separate file) stay. Running, waiting and recent tasks are never touched.
func (r *PostgresTaskRepository) CompactFinishedTasks(ctx context.Context, olderThan time.Time, keepChars int) (CompactResult, error) {
	var res CompactResult
	if keepChars < 100 {
		keepChars = 100
	}
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return res, fmt.Errorf("compact: begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	const old = `SELECT id FROM tasks WHERE status IN ('COMPLETED','FAILED','CANCELLED') AND COALESCE(completed_at, updated_at) < $1`
	tag, err := tx.Exec(ctx, `DELETE FROM task_events WHERE task_id IN (`+old+`)`, olderThan)
	if err != nil {
		return res, fmt.Errorf("compact: events: %w", err)
	}
	res.Events = tag.RowsAffected()
	tag, err = tx.Exec(ctx, `DELETE FROM task_attempts WHERE task_id IN (`+old+`)`, olderThan)
	if err != nil {
		return res, fmt.Errorf("compact: attempts: %w", err)
	}
	res.Attempts = tag.RowsAffected()
	tag, err = tx.Exec(ctx, `
		UPDATE tasks t
		SET output_payload = jsonb_build_object('response', left(t.output_payload->>'response', $2) || '…', 'trimmed', true)
		WHERE t.status IN ('COMPLETED','FAILED','CANCELLED')
		  AND COALESCE(t.completed_at, t.updated_at) < $1
		  AND jsonb_typeof(t.output_payload->'response') = 'string'
		  AND length(t.output_payload->>'response') > $2
		  AND COALESCE(t.output_payload->>'trimmed', '') <> 'true'
		  AND EXISTS (SELECT 1 FROM artifacts a WHERE a.task_id = t.id)`, olderThan, keepChars)
	if err != nil {
		return res, fmt.Errorf("compact: trim: %w", err)
	}
	res.Trimmed = tag.RowsAffected()
	if err := tx.Commit(ctx); err != nil {
		return res, fmt.Errorf("compact: commit: %w", err)
	}
	return res, nil
}

// ClaimNextTaskForHost implements TaskRepository.
func (r *PostgresTaskRepository) ClaimNextTaskForHost(ctx context.Context, userID uuid.UUID, workerID string, caps []string, leaseDuration time.Duration, legacyReadOnly bool) (*domain.Task, error) {
	now := time.Now().UTC()
	leaseExpires := now.Add(leaseDuration)
	if caps == nil {
		caps = []string{}
	}

	query := `
		UPDATE tasks
		SET status = 'RUNNING', claim_generation = claim_generation + 1,
			leased_by = $1, waiting_reason=NULL,
			lease_expires_at = least($2::timestamptz,deadline_at),
			started_at = COALESCE(started_at, $3),
			updated_at = $3
		WHERE id = (
			SELECT id
			FROM tasks
			WHERE user_id = $4 AND (deadline_at IS NULL OR deadline_at > clock_timestamp())
                  AND (COALESCE(input_payload->>'kind','') <> 'phone_app_launch' OR input_payload->>'target_worker'=$1)
                  AND (NOT $6::boolean OR (claim_generation=0 AND input_payload->'requires'='["files"]'::jsonb
                      AND jsonb_typeof(input_payload->'knowledge_search')='object'
                      AND (input_payload - 'requires' - 'knowledge_search')='{}'::jsonb))
			  AND status IN ('QUEUED', 'RETRYING')
			  AND (scheduled_for IS NULL OR scheduled_for <= $3)
			  AND (input_payload->>'host_not_before' IS NULL OR input_payload->>'host_not_before' = '' OR (input_payload->>'host_not_before')::timestamptz <= $3)
			  AND ` + hostCanDoSQL("", "$5") + `
			  AND (` + notAgentJobSQL("") + ` OR ` + agentJobBrainSQL("") + `)
			ORDER BY priority ASC, created_at ASC
			LIMIT 1
			FOR UPDATE SKIP LOCKED
		)
		RETURNING
			id, user_id, workspace_id, parent_id, root_id, assigned_agent_id,
			manager_domain, title, goal, input_payload, output_payload,
			status, priority, idempotency_key, leased_by, lease_expires_at,
			retry_count, max_retries, failure_reason, scheduled_for, started_at, completed_at,
			created_at, updated_at, claim_generation, active_attempt_id, deadline_at, outcome, waiting_reason
	`
	row := r.pool.QueryRow(ctx, query, workerID, leaseExpires, now, userID, caps, legacyReadOnly)
	task, err := scanTask(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("claim next task for host: %w", err)
	}
	return task, nil
}

// ListTasksNeedingHosts implements TaskRepository.
func (r *PostgresTaskRepository) ListTasksNeedingHosts(ctx context.Context, userID uuid.UUID, limit int) ([]*domain.Task, error) {
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	rows, err := r.pool.Query(ctx, `
		SELECT
			id, user_id, workspace_id, parent_id, root_id, assigned_agent_id,
			manager_domain, title, goal, input_payload, output_payload,
			status, priority, idempotency_key, leased_by, lease_expires_at,
			retry_count, max_retries, failure_reason, scheduled_for, started_at, completed_at,
			created_at, updated_at, claim_generation, active_attempt_id, deadline_at, outcome, waiting_reason
		FROM tasks
		WHERE user_id = $1 AND status IN ('QUEUED', 'RETRYING') AND `+needsHandsSQL("")+`
		ORDER BY priority ASC, created_at ASC
		LIMIT $2`, userID, limit)
	if err != nil {
		return nil, fmt.Errorf("list tasks needing hosts: %w", err)
	}
	defer rows.Close()
	out := []*domain.Task{}
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// DeviceWaitReason is what a step that never found a device is told, and what the owner reads.
const DeviceWaitReason = "No laptop or phone running the Griffin host came online in time to do this step. Nothing was done. Start the host (see Devices) and send the request again."

// ExpireStaleDeviceWaits fails steps that need a laptop or phone and have waited, never started, for longer than
// the limit. A live device claims such a step within seconds, so a long wait means none is coming; without this the
// request sat "Running" for days. It returns the ids it failed so their plans can be brought up to date.
func (r *PostgresTaskRepository) ExpireStaleDeviceWaits(ctx context.Context, wait time.Duration) ([]uuid.UUID, error) {
	now := time.Now().UTC()
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin device-wait expiry transaction: %w", err)
	}
	defer tx.Rollback(ctx)
	rows, err := tx.Query(ctx, `SELECT id, user_id, workspace_id, parent_id, root_id, assigned_agent_id,
		manager_domain, title, goal, input_payload, output_payload, status, priority, idempotency_key,
		leased_by, lease_expires_at, retry_count, max_retries, failure_reason, scheduled_for, started_at,
		completed_at, created_at, updated_at, claim_generation, active_attempt_id, deadline_at, outcome, waiting_reason
		FROM tasks WHERE status IN ('QUEUED','RETRYING') AND started_at IS NULL
		AND COALESCE(scheduled_for,created_at) < $1 AND `+needsHandsSQL("")+`
		AND COALESCE(input_payload->>'kind','') <> 'jj_turn'
		ORDER BY COALESCE(scheduled_for,created_at),id LIMIT 100 FOR UPDATE SKIP LOCKED`, now.Add(-wait))
	if err != nil {
		return nil, fmt.Errorf("select stale device waits: %w", err)
	}
	var candidates []*domain.Task
	for rows.Next() {
		task, scanErr := scanTask(rows)
		if scanErr != nil {
			rows.Close()
			return nil, fmt.Errorf("scan stale device wait: %w", scanErr)
		}
		candidates = append(candidates, task)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, fmt.Errorf("read stale device waits: %w", err)
	}
	rows.Close()

	repo := NewPostgresTaskRepository(tx)
	var ids []uuid.UUID
	for _, task := range candidates {
		failed, err := scanTask(tx.QueryRow(ctx, `UPDATE tasks SET status='FAILED', failure_reason=$1,
			outcome='blocked', waiting_reason='device_offline',
			completed_at=$2, updated_at=$2, leased_by=NULL, lease_expires_at=NULL
			WHERE id=$3 AND status IN ('QUEUED','RETRYING') RETURNING id, user_id, workspace_id, parent_id, root_id, assigned_agent_id,
			manager_domain, title, goal, input_payload, output_payload, status, priority, idempotency_key,
			leased_by, lease_expires_at, retry_count, max_retries, failure_reason, scheduled_for, started_at,
			completed_at, created_at, updated_at, claim_generation, active_attempt_id, deadline_at, outcome, waiting_reason`,
			DeviceWaitReason, now, task.ID))
		if err != nil {
			return nil, fmt.Errorf("fail stale device wait: %w", err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO task_events(task_id,user_id,event_type,message,metadata,created_at)
			VALUES($1,$2,'STATUS_CHANGE','Failed: no device came online to do this step',
			jsonb_build_object('previous_status',$3::text,'new_status','FAILED','reason','device_offline'),$4)`,
			failed.ID, failed.UserID, task.Status, now); err != nil {
			return nil, fmt.Errorf("record stale device wait failure: %w", err)
		}
		if err := repo.publishJob(ctx, failed, domain.FailedJobPublication(failed, DeviceWaitReason)); err != nil {
			return nil, fmt.Errorf("publish stale device wait failure: %w", err)
		}
		if next := domain.NextCadenceTask(failed, now); next != nil {
			if err := repo.ensureCadenceSuccessor(ctx, failed, next); err != nil {
				return nil, fmt.Errorf("persist stale device cadence successor: %w", err)
			}
		}
		ids = append(ids, failed.ID)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit device-wait expiry transaction: %w", err)
	}
	return ids, nil
}

// DeferToHost puts a running task back in the queue and marks it as needing a host that runs an agent, so only
// a laptop host (with tools) claims it from here on.
func (r *PostgresTaskRepository) DeferToHost(ctx context.Context, taskID uuid.UUID) error {
	cmd, err := r.pool.Exec(ctx, `
		UPDATE tasks
		SET status = 'QUEUED',
		    input_payload = jsonb_set(COALESCE(NULLIF(input_payload::text, 'null'), '{}')::jsonb, '{requires}', '["agent"]'::jsonb),
		    leased_by = NULL, lease_expires_at = NULL, started_at = NULL, updated_at = NOW()
		WHERE id = $1 AND status = 'RUNNING' AND (($2::bigint IS NULL AND active_attempt_id IS NULL) OR (claim_generation=$2 AND lease_expires_at>clock_timestamp()))`, taskID, domain.TaskClaimGeneration(ctx, taskID))
	if err != nil {
		return fmt.Errorf("defer task to host: %w", err)
	}
	if cmd.RowsAffected() == 0 {
		return domain.ErrInvalidTransition
	}
	return nil
}

// DueReminders lists the user's reminder tasks that are waiting and whose time has come. It uses the
// (user_id, status) index, so it is cheap when nothing is due.
func (r *PostgresTaskRepository) DueReminders(ctx context.Context, userID uuid.UUID, now time.Time, limit int) ([]*domain.Task, error) {
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	rows, err := r.pool.Query(ctx, `
		SELECT
			id, user_id, workspace_id, parent_id, root_id, assigned_agent_id,
			manager_domain, title, goal, input_payload, output_payload,
			status, priority, idempotency_key, leased_by, lease_expires_at,
			retry_count, max_retries, failure_reason, scheduled_for, started_at, completed_at,
			created_at, updated_at, claim_generation, active_attempt_id, deadline_at, outcome, waiting_reason
		FROM tasks
		WHERE user_id = $1 AND status IN ('QUEUED', 'RETRYING') AND scheduled_for <= $2
		  AND left(title, length($3::text)) = $3::text
		ORDER BY scheduled_for ASC
		LIMIT $4`, userID, now, domain.ReminderTitlePrefix, limit)
	if err != nil {
		return nil, fmt.Errorf("due reminders: %w", err)
	}
	defer rows.Close()
	var out []*domain.Task
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// FinishReminder completes a waiting reminder task without a worker. It reports whether this call completed it,
// so two polls finishing the same reminder at once are harmless: one wins, the other sees false.
func (r *PostgresTaskRepository) FinishReminder(ctx context.Context, taskID uuid.UUID, output json.RawMessage) (bool, error) {
	now := time.Now().UTC()
	cmd, err := r.pool.Exec(ctx, `
		UPDATE tasks
		SET status = 'COMPLETED', output_payload = $1, completed_at = $2, started_at = COALESCE(started_at, $2), updated_at = $2
		WHERE id = $3 AND status IN ('QUEUED', 'RETRYING')`, output, now, taskID)
	if err != nil {
		return false, fmt.Errorf("finish reminder: %w", err)
	}
	return cmd.RowsAffected() > 0, nil
}

// LeaseNextCodeTask implements TaskRepository. Unlike the other lease queries it leaves started_at alone, so a task
// that code then declines goes back exactly as it was.
func (r *PostgresTaskRepository) LeaseNextCodeTask(ctx context.Context, workerID string, leaseDuration time.Duration, exclude []uuid.UUID) (*domain.Task, error) {
	now := time.Now().UTC()
	// Sent as text: the production pooler runs the simple protocol, which cannot encode a []uuid.UUID.
	skip := make([]string, 0, len(exclude))
	for _, id := range exclude {
		skip = append(skip, id.String())
	}
	row := r.pool.QueryRow(ctx, `
		UPDATE tasks
		SET status = 'RUNNING', leased_by = $1, lease_expires_at = $2, updated_at = $3
		WHERE id = (
			SELECT id
			FROM tasks
			WHERE status IN ('QUEUED', 'RETRYING')
			  AND leased_by IS NULL
			  AND (scheduled_for IS NULL OR scheduled_for <= $3)
			  AND (NOT (`+needsHandsSQL("")+`) OR input_payload->>'kind' = 'jj_turn' OR `+agentJobBrainSQL("")+`)
			  AND (`+notAgentJobSQL("")+` OR `+agentJobBrainSQL("")+`)
			  AND NOT (id::text = ANY($4::text[]))
			ORDER BY priority ASC, created_at ASC
			LIMIT 1
			FOR UPDATE SKIP LOCKED
		)
		RETURNING
			id, user_id, workspace_id, parent_id, root_id, assigned_agent_id,
			manager_domain, title, goal, input_payload, output_payload,
			status, priority, idempotency_key, leased_by, lease_expires_at,
			retry_count, max_retries, failure_reason, scheduled_for, started_at, completed_at,
			created_at, updated_at, claim_generation, active_attempt_id, deadline_at, outcome, waiting_reason`, workerID, now.Add(leaseDuration), now, skip)
	task, err := scanTask(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("lease next code task: %w", err)
	}
	return task, nil
}

// MarkAgentJobsWaitingForProvider records the missing inline executor on due cloud jobs.
// Jobs assigned to a JJ brain remain eligible for their registered host.
func (r *PostgresTaskRepository) MarkAgentJobsWaitingForProvider(ctx context.Context) error {
	_, err := r.pool.Exec(ctx, `
        UPDATE tasks SET waiting_reason='provider_unavailable', updated_at=now()
        WHERE status IN ('QUEUED','RETRYING') AND leased_by IS NULL
          AND (scheduled_for IS NULL OR scheduled_for <= now())
          AND NOT (`+notAgentJobSQL("")+`) AND NOT COALESCE(`+agentJobBrainSQL("")+`,false)
          AND waiting_reason IS DISTINCT FROM 'provider_unavailable'`)
	return err
}

// LeaseNextAgentJob leases the due agent job that has waited longest since it last ran, so several jobs take turns
// on the tick. Like LeaseNextCodeTask it leaves started_at alone and takes the excluded ids as text.
func (r *PostgresTaskRepository) LeaseNextAgentJob(ctx context.Context, workerID string, leaseDuration time.Duration, exclude []uuid.UUID) (*domain.Task, error) {
	now := time.Now().UTC()
	skip := make([]string, 0, len(exclude))
	for _, id := range exclude {
		skip = append(skip, id.String())
	}
	row := r.pool.QueryRow(ctx, `
		UPDATE tasks
		SET status = 'RUNNING', waiting_reason=NULL, leased_by = $1, lease_expires_at = $2, started_at = COALESCE(started_at, $3), updated_at = $3
		WHERE id = (
			SELECT id
			FROM tasks
			WHERE status IN ('QUEUED', 'RETRYING')
			  AND leased_by IS NULL
			  AND (scheduled_for IS NULL OR scheduled_for <= $3)
			  AND NOT (`+notAgentJobSQL("")+`)
			  AND NOT (id::text = ANY($4::text[]))
			ORDER BY updated_at ASC
			LIMIT 1
			FOR UPDATE SKIP LOCKED
		)
		RETURNING
			id, user_id, workspace_id, parent_id, root_id, assigned_agent_id,
			manager_domain, title, goal, input_payload, output_payload,
			status, priority, idempotency_key, leased_by, lease_expires_at,
			retry_count, max_retries, failure_reason, scheduled_for, started_at, completed_at,
			created_at, updated_at, claim_generation, active_attempt_id, deadline_at, outcome, waiting_reason`, workerID, now.Add(leaseDuration), now, skip)
	task, err := scanTask(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("lease next agent job: %w", err)
	}
	return task, nil
}

// ReleaseLeasedTask implements TaskRepository.
func (r *PostgresTaskRepository) ReleaseLeasedTask(ctx context.Context, taskID uuid.UUID, workerID string) (bool, error) {
	cmd, err := r.pool.Exec(ctx, `
		UPDATE tasks
		SET status = 'QUEUED', leased_by = NULL, lease_expires_at = NULL, updated_at = $3
		WHERE id = $1 AND leased_by = $2 AND status = 'RUNNING'`, taskID, workerID, time.Now().UTC())
	if err != nil {
		return false, fmt.Errorf("release leased task: %w", err)
	}
	return cmd.RowsAffected() > 0, nil
}

func (r *PostgresTaskRepository) DeferForProvider(ctx context.Context, taskID uuid.UUID, workerID string, retryAt time.Time) error {
	cmd, err := r.pool.Exec(ctx, `
        WITH deferred AS (
            UPDATE tasks SET status='RETRYING', scheduled_for=$3, waiting_reason='provider_quota',
                failure_reason='AGY quota exhausted', leased_by=NULL, lease_expires_at=NULL, updated_at=now()
            WHERE id=$1 AND leased_by=$2 AND lease_expires_at>clock_timestamp() AND status='RUNNING'
              AND (($4::bigint IS NULL AND active_attempt_id IS NULL) OR claim_generation=$4)
            RETURNING id,user_id
        )
        INSERT INTO task_events(task_id,user_id,event_type,message,metadata)
        SELECT id,user_id,'PROVIDER_WAIT','AGY quota exhausted; task will resume after reset',
               jsonb_build_object('retry_at',$3::timestamptz) FROM deferred`,
		taskID, workerID, retryAt, domain.TaskClaimGeneration(ctx, taskID))
	if err != nil {
		return fmt.Errorf("defer for provider: %w", err)
	}
	if cmd.RowsAffected() == 0 {
		return domain.ErrLeaseExpired
	}
	return nil
}

// UsersWithDueReminders implements TaskRepository.
func (r *PostgresTaskRepository) UsersWithDueReminders(ctx context.Context, now time.Time, limit int) ([]uuid.UUID, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := r.pool.Query(ctx, `
		SELECT DISTINCT user_id
		FROM tasks
		WHERE status IN ('QUEUED', 'RETRYING') AND scheduled_for <= $1
		  AND left(title, length($2::text)) = $2::text
		LIMIT $3`, now, domain.ReminderTitlePrefix, limit)
	if err != nil {
		return nil, fmt.Errorf("users with due reminders: %w", err)
	}
	defer rows.Close()
	var out []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// ClaimTaskByID claims and leases a specific task by its ID if it is QUEUED or RETRYING.
func (r *PostgresTaskRepository) ClaimTaskByID(ctx context.Context, taskID uuid.UUID, workerID string, leaseDuration time.Duration) (*domain.Task, error) {
	now := time.Now().UTC()
	leaseExpires := now.Add(leaseDuration)

	query := `
		UPDATE tasks
		SET 
			status = 'RUNNING',
			leased_by = $1,
			lease_expires_at = $2,
			started_at = COALESCE(started_at, $3),
			updated_at = $3
		WHERE id = $4
		  AND status IN ('QUEUED', 'RETRYING')
		  AND (leased_by IS NULL OR lease_expires_at < $3)
		RETURNING 
			id, user_id, workspace_id, parent_id, root_id, assigned_agent_id,
			manager_domain, title, goal, input_payload, output_payload,
			status, priority, idempotency_key, leased_by, lease_expires_at,
			retry_count, max_retries, failure_reason, scheduled_for, started_at, completed_at,
			created_at, updated_at, claim_generation, active_attempt_id, deadline_at, outcome, waiting_reason
	`

	row := r.pool.QueryRow(ctx, query, workerID, leaseExpires, now, taskID)
	task, err := scanTask(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil // Could not claim (already claimed, running, or not found)
		}
		return nil, fmt.Errorf("claim task by id: %w", err)
	}

	return task, nil
}

func (r *PostgresTaskRepository) publishJob(ctx context.Context, task *domain.Task, publication *domain.JobPublication) error {
	if publication == nil {
		return nil
	}
	var owns bool
	if err := r.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM agent_conversations WHERE id=$1 AND user_id=$2)`, publication.ConversationID, task.UserID).Scan(&owns); err != nil {
		return err
	}
	if !owns {
		return fmt.Errorf("publish job result: %w", domain.ErrForbidden)
	}
	_, err := r.pool.Exec(ctx, `INSERT INTO agent_turns(id,conversation_id,user_id,role,text) VALUES($1,$2,$3,'assistant',$4) ON CONFLICT(id) DO NOTHING`, publication.ID, publication.ConversationID, task.UserID, publication.Text)
	if err != nil {
		return fmt.Errorf("publish job result: %w", err)
	}
	return nil
}

// DueProposalPublications finds only completion work persisted by the new writer.
func (r *PostgresTaskRepository) DueProposalPublications(ctx context.Context) ([]uuid.UUID, error) {
	rows, err := r.pool.Query(ctx, `SELECT t.id FROM scheduled_operations o JOIN tasks t ON t.id::text=o.run_key AND t.user_id=o.user_id
 WHERE o.op_type='completion_proposals' AND t.status='COMPLETED' AND o.attempts<10
 AND ((o.status='failed' AND o.next_attempt_at<=now()) OR (o.status='running' AND o.lease_expires_at<now()))
 ORDER BY o.created_at,o.id LIMIT 20`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// A savepoint contains a duplicate insert so an already persisted successor
// cannot abort a resumed task's enclosing completion/failure transaction.
func (r *PostgresTaskRepository) ensureCadenceSuccessor(ctx context.Context, parent, next *domain.Task) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	_, err = NewPostgresTaskRepository(tx).CreateTask(ctx, next)
	if err == nil {
		return tx.Commit(ctx)
	}
	if !errors.Is(err, domain.ErrIdempotentConflict) {
		return err
	}
	if err := tx.Rollback(ctx); err != nil {
		return err
	}
	existing, err := r.GetTaskByID(ctx, next.ID)
	if err != nil {
		return err
	}
	var payload map[string]any
	if existing.UserID != parent.UserID || json.Unmarshal(existing.InputPayload, &payload) != nil || payload[domain.FollowUpOfKey] != parent.ID.String() {
		return domain.ErrConflict
	}
	return nil
}
