-- Rolling back application binaries can retain these additive columns.
DO $$ BEGIN
    IF EXISTS (SELECT 1 FROM tasks WHERE outcome IS NOT NULL OR deadline_at IS NOT NULL OR waiting_reason IS NOT NULL) THEN
        RAISE EXCEPTION 'retain or archive task outcomes and pending intents before removing their schema';
    END IF;
END $$;
DROP INDEX tasks_phone_launch_key;
DROP INDEX tasks_dispatch_deadline;
ALTER TABLE tasks DROP COLUMN deadline_at, DROP COLUMN waiting_reason, DROP COLUMN outcome;
