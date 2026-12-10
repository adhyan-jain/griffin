DROP INDEX IF EXISTS idx_assessments_inbound_event;
DROP INDEX IF EXISTS idx_inbound_events_source_ref;
ALTER TABLE inbound_events DROP COLUMN IF EXISTS source_ref;
