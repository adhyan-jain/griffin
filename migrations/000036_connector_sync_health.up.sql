-- Keep an owner-scoped record of the latest connector sync attempt and result.
CREATE TABLE IF NOT EXISTS connector_sync_state (
    user_id UUID NOT NULL REFERENCES auth.users(id) ON DELETE CASCADE,
    source TEXT NOT NULL CHECK (source <> ''),
    attempt_id UUID NOT NULL,
    cursor TEXT NOT NULL DEFAULT '',
    last_attempt_at TIMESTAMPTZ NOT NULL,
    last_status TEXT NOT NULL CHECK (last_status IN ('running','succeeded','failed')),
    last_success_at TIMESTAMPTZ,
    last_item_count INTEGER NOT NULL DEFAULT 0 CHECK (last_item_count >= 0),
    last_error_code TEXT,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, source),
    CHECK ((last_status = 'failed') = (last_error_code IS NOT NULL))
);

CREATE INDEX IF NOT EXISTS idx_connector_sync_state_recent
    ON connector_sync_state (user_id, last_attempt_at DESC);

ALTER TABLE connector_sync_state ENABLE ROW LEVEL SECURITY;
ALTER TABLE connector_sync_state FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS connector_sync_state_owner_policy ON connector_sync_state;
CREATE POLICY connector_sync_state_owner_policy ON connector_sync_state
    USING (user_id = auth.uid()) WITH CHECK (user_id = auth.uid());
