-- Maintenance-window operation after staging rehearsal and exact-row review.
-- Supply approved_fingerprint from outcome-baseline.sql via psql -v.
-- It covers every candidate in this database, including original telemetry.
\set ON_ERROR_STOP on
BEGIN;
SET LOCAL statement_timeout = '30s';
SET LOCAL lock_timeout = '2s';
SET LOCAL row_security = off;
LOCK TABLE tasks, task_attempts IN SHARE ROW EXCLUSIVE MODE;
\ir stale-attempt-fingerprint.sql
SELECT set_config('griffin.reviewed', :'approved_fingerprint', true),
       set_config('griffin.observed', :'candidate_fingerprint', true);
DO $$
BEGIN
    IF current_setting('griffin.reviewed') <> current_setting('griffin.observed') THEN
        RAISE EXCEPTION 'candidate set or evidence changed; review a fresh inventory';
    END IF;
END $$;

WITH candidates AS MATERIALIZED (
    SELECT a.id, a.task_id, a.status, a.completed_at, t.status AS task_status
    FROM task_attempts a JOIN tasks t ON t.id = a.task_id
    WHERE a.status = 'RUNNING' AND t.status IN ('COMPLETED', 'FAILED', 'CANCELLED')
), recorded AS (
    INSERT INTO task_events(task_id, event_type, message, metadata)
    SELECT task_id, 'ATTEMPT_RECONCILED', 'Historical attempt ended with unknown execution outcome',
           jsonb_build_object('attempt_id', id, 'previous_status', status, 'previous_completed_at', completed_at,
                              'task_status', task_status, 'disposition', 'UNKNOWN',
                              'review_fingerprint', current_setting('griffin.reviewed'))
    FROM candidates
    RETURNING (metadata->>'attempt_id')::uuid AS attempt_id
)
UPDATE task_attempts a SET status = 'UNKNOWN'
FROM recorded WHERE recorded.attempt_id = a.id;
COMMIT;
