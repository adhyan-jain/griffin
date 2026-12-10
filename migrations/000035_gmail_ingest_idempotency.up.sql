ALTER TABLE inbound_events ADD COLUMN IF NOT EXISTS source_ref TEXT;
CREATE UNIQUE INDEX IF NOT EXISTS idx_inbound_events_source_ref
    ON inbound_events(user_id, source, source_ref) WHERE source_ref IS NOT NULL;

CREATE UNIQUE INDEX IF NOT EXISTS idx_assessments_inbound_event
    ON assessments(inbound_event_id) WHERE inbound_event_id IS NOT NULL;
