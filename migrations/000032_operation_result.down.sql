-- Remove the reader/writer first. Preserve collected evidence across a rollback.
DO $$ BEGIN
    IF EXISTS (SELECT 1 FROM scheduled_operations WHERE result IS NOT NULL) THEN
        RAISE EXCEPTION 'archive occurrence results before removing the result column';
    END IF;
END $$;
ALTER TABLE scheduled_operations DROP COLUMN result;
