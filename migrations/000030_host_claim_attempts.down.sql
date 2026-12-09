-- Drain bound claims before reverting this schema. Closed attempt and event rows are retained.
DO $$ BEGIN
    IF EXISTS (SELECT 1 FROM tasks WHERE active_attempt_id IS NOT NULL) THEN
        RAISE EXCEPTION 'active task attempts must drain before rollback';
    END IF;
END $$;
DROP TRIGGER track_task_attempt ON tasks;
DROP FUNCTION track_task_attempt();
ALTER TABLE tasks DROP COLUMN active_attempt_id, DROP COLUMN claim_generation;
