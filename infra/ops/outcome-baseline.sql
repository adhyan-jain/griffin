-- Run from psql against schema 27 or later. The report contains operational IDs only.
\set ON_ERROR_STOP on
BEGIN TRANSACTION ISOLATION LEVEL REPEATABLE READ READ ONLY;
SET LOCAL statement_timeout = '20s';
-- Fail instead of returning a partial inventory when the role is subject to RLS.
SET LOCAL row_security = off;
SELECT transaction_timestamp() AS snapshot_at, current_database() AS database;
SELECT version, checksum FROM schema_migrations ORDER BY version;
SELECT id AS schedule_id, is_paused FROM schedules ORDER BY id;
SELECT status, count(*) AS tasks FROM tasks GROUP BY status ORDER BY status;
SELECT count(*) AS attempts, count(usage) AS attempts_with_usage FROM task_attempts;
SELECT count(*) AS operations FROM scheduled_operations;
-- Missing profile rows would prevent the event backfill in migration 29.
SELECT count(*) AS events_missing_profile
FROM task_events e JOIN tasks t ON t.id = e.task_id
LEFT JOIN profiles p ON p.id = t.user_id WHERE p.id IS NULL;
-- Candidate disposition is unknown until independently corroborated. Never infer a
-- provider or a successful attempt from the terminal state of the enclosing task.
SELECT a.id AS attempt_id, a.task_id, a.attempt_number, a.status AS attempt_status,
       t.status AS task_status, a.started_at, a.completed_at AS attempt_completed_at,
       t.completed_at AS task_completed_at, a.actual_provider, a.usage IS NOT NULL AS has_usage,
       'unknown' AS proposed_disposition
FROM task_attempts a JOIN tasks t ON t.id = a.task_id
WHERE a.status = 'RUNNING' AND t.status IN ('COMPLETED', 'FAILED', 'CANCELLED')
ORDER BY a.task_id, a.attempt_number, a.id;
\ir stale-attempt-fingerprint.sql
\echo candidate_count :candidate_count candidate_fingerprint :candidate_fingerprint
ROLLBACK;
