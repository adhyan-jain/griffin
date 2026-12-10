-- Durable, idempotent hand-off for work that must happen after a task commits.
CREATE TABLE IF NOT EXISTS task_completion_effects (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    task_id UUID NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    user_id UUID NOT NULL REFERENCES profiles(id) ON DELETE CASCADE,
    effect_key TEXT NOT NULL,
    effect_type TEXT NOT NULL,
    payload JSONB NOT NULL DEFAULT '{}'::jsonb,
    status TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','running','done','dead')),
    attempts INTEGER NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    lease_generation BIGINT NOT NULL DEFAULT 0,
    available_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    lease_expires_at TIMESTAMPTZ,
    last_error TEXT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    completed_at TIMESTAMPTZ,
    UNIQUE (task_id, effect_key)
);

CREATE INDEX IF NOT EXISTS idx_task_completion_effects_pending
    ON task_completion_effects (available_at, created_at)
    WHERE status IN ('pending','running');

ALTER TABLE task_completion_effects ENABLE ROW LEVEL SECURITY;
ALTER TABLE task_completion_effects FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS task_completion_effects_owner_policy ON task_completion_effects;
CREATE POLICY task_completion_effects_owner_policy ON task_completion_effects
    USING (user_id = auth.uid()) WITH CHECK (user_id = auth.uid());
