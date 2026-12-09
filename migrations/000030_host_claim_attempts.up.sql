-- A new writer opts a claim into database-owned attempt accounting by
-- advancing claim_generation. Old binaries can keep using their existing path.
ALTER TABLE tasks ADD COLUMN claim_generation bigint NOT NULL DEFAULT 0,
                  ADD COLUMN active_attempt_id uuid;
CREATE FUNCTION track_task_attempt() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    disposition text;
    finished timestamptz;
BEGIN
    IF NEW.claim_generation <> OLD.claim_generation THEN
        IF NEW.claim_generation <> OLD.claim_generation + 1 OR OLD.active_attempt_id IS NOT NULL
           OR NEW.leased_by IS NULL OR NEW.status <> 'RUNNING' THEN
            RAISE EXCEPTION 'invalid task claim transition';
        END IF;
        INSERT INTO task_attempts(task_id, worker_id, attempt_number, status)
        VALUES (NEW.id, NEW.leased_by, COALESCE((SELECT max(attempt_number) FROM task_attempts
                WHERE task_id = NEW.id), 0) + 1, 'RUNNING')
        RETURNING id INTO NEW.active_attempt_id;
    ELSIF OLD.active_attempt_id IS NOT NULL AND
          (NEW.status NOT IN ('RUNNING','VERIFYING') OR NEW.leased_by IS DISTINCT FROM OLD.leased_by) THEN
        finished := clock_timestamp();
        disposition := CASE
            WHEN NEW.status IN ('RETRYING','FAILED') AND NEW.failure_reason = 'lease expired without heartbeat' THEN 'TIMED_OUT'
            WHEN NEW.status IN ('RETRYING','BLOCKED_AWAITING_PROVIDER') THEN 'FAILED'
            WHEN NEW.status = 'QUEUED' THEN 'RELEASED'
            ELSE NEW.status::text END;
        UPDATE task_attempts SET status = disposition, completed_at = finished,
            duration_ms = greatest(0, least(2147483647, extract(epoch FROM finished - started_at)*1000))::integer,
            error_message = CASE WHEN disposition IN ('FAILED','TIMED_OUT','CANCELLED') THEN NEW.failure_reason END
        WHERE id = OLD.active_attempt_id AND task_id = OLD.id AND worker_id = OLD.leased_by AND status = 'RUNNING';
        IF NOT FOUND THEN RAISE EXCEPTION 'task claim lost its active attempt'; END IF;
        INSERT INTO task_events(task_id, event_type, message, metadata)
        VALUES (NEW.id, 'ATTEMPT_CLOSED', 'Task claim ended', jsonb_build_object(
            'claim_generation', OLD.claim_generation, 'attempt_id', OLD.active_attempt_id,
            'attempt_status', disposition, 'task_status', NEW.status));
        NEW.active_attempt_id := NULL;
    END IF;
    RETURN NEW;
END $$;
CREATE TRIGGER track_task_attempt BEFORE UPDATE OF status, leased_by, claim_generation ON tasks
FOR EACH ROW EXECUTE FUNCTION track_task_attempt();
