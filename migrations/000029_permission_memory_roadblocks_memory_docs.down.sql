ALTER TABLE inbound_events DROP COLUMN IF EXISTS links;
ALTER TABLE inbound_events DROP COLUMN IF EXISTS deadline_at;
ALTER TABLE inbound_events DROP COLUMN IF EXISTS triage_p;
ALTER TABLE inbound_events DROP COLUMN IF EXISTS triage_class;
DROP TABLE IF EXISTS task_usage;
DROP TABLE IF EXISTS task_quality;
DROP TABLE IF EXISTS memory_doc_versions;
DROP TABLE IF EXISTS memory_docs;
DROP TRIGGER IF EXISTS trg_task_event_user_id ON task_events;
DROP FUNCTION IF EXISTS set_task_event_user_id();
DROP POLICY IF EXISTS task_events_user_policy ON task_events;
ALTER TABLE task_events DROP COLUMN IF EXISTS payload;
ALTER TABLE task_events DROP COLUMN IF EXISTS kind;
ALTER TABLE task_events DROP COLUMN IF EXISTS seq;
ALTER TABLE task_events DROP COLUMN IF EXISTS user_id;
CREATE POLICY task_events_user_policy ON task_events FOR ALL USING (
    EXISTS (SELECT 1 FROM tasks WHERE tasks.id = task_events.task_id AND tasks.user_id = auth.uid())
) WITH CHECK (
    EXISTS (SELECT 1 FROM tasks WHERE tasks.id = task_events.task_id AND tasks.user_id = auth.uid())
);
DROP TABLE IF EXISTS roadblocks;
DROP TABLE IF EXISTS permission_memory;
