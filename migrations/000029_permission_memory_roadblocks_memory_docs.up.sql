-- 000029: permission memory (ADR-146), roadblocks + task events (ADR-147), memory triad (ADR-146),
-- output quality verdicts and usage telemetry (ADR-145). Every table is per user under forced RLS.

CREATE TABLE IF NOT EXISTS permission_memory (
    user_id                        UUID        NOT NULL REFERENCES profiles(id) ON DELETE CASCADE,
    permission_key                 TEXT        NOT NULL CHECK (length(permission_key) BETWEEN 3 AND 300),
    action_class                   TEXT        NOT NULL CHECK (action_class IN ('read','draft','send','submit','buy','delete','call')),
    times_approved                 INTEGER     NOT NULL DEFAULT 0 CHECK (times_approved >= 0),
    times_denied                   INTEGER     NOT NULL DEFAULT 0 CHECK (times_denied >= 0),
    times_edited                   INTEGER     NOT NULL DEFAULT 0 CHECK (times_edited >= 0),
    consecutive_unedited_approvals INTEGER     NOT NULL DEFAULT 0 CHECK (consecutive_unedited_approvals >= 0),
    last_denied_at                 TIMESTAMPTZ NULL,
    last_decision_at               TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    suggestion_state               TEXT        NOT NULL DEFAULT 'none'
                                   CHECK (suggestion_state IN ('none','suggested','accepted','dismissed')),
    suggested_at                   TIMESTAMPTZ NULL,
    dismissed_until                TIMESTAMPTZ NULL,
    accepted_rule                  JSONB       NULL,
    notes                          TEXT        NOT NULL DEFAULT '',
    last_updated                   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (user_id, permission_key)
);
CREATE INDEX IF NOT EXISTS idx_permission_memory_suggested
    ON permission_memory (user_id, suggested_at DESC) WHERE suggestion_state = 'suggested';

CREATE TABLE IF NOT EXISTS roadblocks (
    id                  UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id             UUID        NOT NULL REFERENCES profiles(id) ON DELETE CASCADE,
    task_id             UUID        NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    question            TEXT        NOT NULL CHECK (length(question) BETWEEN 3 AND 2000),
    options             JSONB       NOT NULL DEFAULT '[]'::jsonb CHECK (jsonb_typeof(options) = 'array'),
    allows_custom_input BOOLEAN     NOT NULL DEFAULT false,
    default_option      TEXT        NULL,
    status              TEXT        NOT NULL DEFAULT 'open' CHECK (status IN ('open','answered','expired','cancelled')),
    response            TEXT        NULL,
    responded_via       TEXT        NULL CHECK (responded_via IN ('web','android','voice','chat','expiry')),
    responded_at        TIMESTAMPTZ NULL,
    expires_at          TIMESTAMPTZ NOT NULL DEFAULT (NOW() + INTERVAL '24 hours'),
    created_at          TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CHECK (jsonb_array_length(options) > 0 OR allows_custom_input)
);
CREATE UNIQUE INDEX IF NOT EXISTS uq_roadblocks_one_open_per_task ON roadblocks (task_id) WHERE status = 'open';
CREATE INDEX IF NOT EXISTS idx_roadblocks_user_open ON roadblocks (user_id, created_at DESC) WHERE status = 'open';
CREATE INDEX IF NOT EXISTS idx_roadblocks_expiry ON roadblocks (expires_at) WHERE status = 'open';

-- Extend existing task_events table with streaming fields (ADR-147)
ALTER TABLE task_events ADD COLUMN IF NOT EXISTS user_id UUID REFERENCES profiles(id) ON DELETE CASCADE;
ALTER TABLE task_events ADD COLUMN IF NOT EXISTS seq BIGSERIAL;
ALTER TABLE task_events ADD COLUMN IF NOT EXISTS kind TEXT CHECK (kind IS NULL OR kind IN ('stdout','stderr','tool_call','tool_result','step_start','step_end','note'));
ALTER TABLE task_events ADD COLUMN IF NOT EXISTS payload JSONB NOT NULL DEFAULT '{}'::jsonb;

-- Backfill user_id from tasks
UPDATE task_events te SET user_id = t.user_id FROM tasks t WHERE te.task_id = t.id AND te.user_id IS NULL;

-- Automatically populate user_id from parent task if not provided on insert
CREATE OR REPLACE FUNCTION set_task_event_user_id() RETURNS TRIGGER AS $$
BEGIN
    IF NEW.user_id IS NULL THEN
        SELECT user_id INTO NEW.user_id FROM tasks WHERE id = NEW.task_id;
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS trg_task_event_user_id ON task_events;
CREATE TRIGGER trg_task_event_user_id
BEFORE INSERT ON task_events
FOR EACH ROW EXECUTE FUNCTION set_task_event_user_id();

CREATE INDEX IF NOT EXISTS idx_task_events_task_seq ON task_events (task_id, seq);
CREATE INDEX IF NOT EXISTS idx_task_events_created ON task_events (created_at);

CREATE TABLE IF NOT EXISTS memory_docs (
    user_id    UUID        NOT NULL REFERENCES profiles(id) ON DELETE CASCADE,
    kind       TEXT        NOT NULL CHECK (kind IN ('soul','user','memory')),
    content    TEXT        NOT NULL DEFAULT '' CHECK (length(content) <= 200000),
    version    INTEGER     NOT NULL DEFAULT 1 CHECK (version >= 1),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (user_id, kind)
);
CREATE TABLE IF NOT EXISTS memory_doc_versions (
    user_id    UUID        NOT NULL REFERENCES profiles(id) ON DELETE CASCADE,
    kind       TEXT        NOT NULL CHECK (kind IN ('soul','user','memory')),
    version    INTEGER     NOT NULL CHECK (version >= 1),
    content    TEXT        NOT NULL,
    edited_by  TEXT        NOT NULL CHECK (edited_by IN ('owner','jj','seed')),
    s3_key     TEXT        NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (user_id, kind, version)
);

CREATE TABLE IF NOT EXISTS task_quality (
    task_id    UUID        PRIMARY KEY REFERENCES tasks(id) ON DELETE CASCADE,
    user_id    UUID        NOT NULL REFERENCES profiles(id) ON DELETE CASCADE,
    seq        BIGSERIAL   NOT NULL,
    score      REAL        NOT NULL CHECK (score >= 0 AND score <= 1),
    verdict    TEXT        NOT NULL CHECK (verdict IN ('OK','DEGRADED_NEEDS_REVIEW')),
    reasons    JSONB       NOT NULL DEFAULT '[]'::jsonb,
    scorer     TEXT        NOT NULL DEFAULT 'system1',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_task_quality_user_seq ON task_quality (user_id, seq);
CREATE INDEX IF NOT EXISTS idx_task_quality_degraded ON task_quality (user_id, created_at DESC) WHERE verdict = 'DEGRADED_NEEDS_REVIEW';

CREATE TABLE IF NOT EXISTS task_usage (
    id            UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id       UUID        NOT NULL REFERENCES profiles(id) ON DELETE CASCADE,
    task_id       UUID        NULL REFERENCES tasks(id) ON DELETE SET NULL,
    engine        TEXT        NOT NULL CHECK (engine IN ('agy_ec2','agy_laptop','gemini_api','ollama','jev','system1')),
    model         TEXT        NOT NULL DEFAULT '',
    input_tokens  INTEGER     NOT NULL DEFAULT 0 CHECK (input_tokens >= 0),
    output_tokens INTEGER     NOT NULL DEFAULT 0 CHECK (output_tokens >= 0),
    duration_ms   INTEGER     NOT NULL DEFAULT 0 CHECK (duration_ms >= 0),
    vram_peak_mb  INTEGER     NULL CHECK (vram_peak_mb >= 0),
    energy_j      REAL        NULL CHECK (energy_j >= 0),
    flops_est     DOUBLE PRECISION NULL CHECK (flops_est >= 0),
    cost_usd      NUMERIC(10,6) NOT NULL DEFAULT 0 CHECK (cost_usd >= 0),
    created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_task_usage_user_created ON task_usage (user_id, created_at DESC);

ALTER TABLE inbound_events ADD COLUMN IF NOT EXISTS triage_class TEXT NULL
    CHECK (triage_class IN ('POSITIVE_INTEREST','ASSESSMENT_LINK','REJECTION','OUT_OF_OFFICE','SPAM'));
ALTER TABLE inbound_events ADD COLUMN IF NOT EXISTS triage_p REAL NULL CHECK (triage_p >= 0 AND triage_p <= 1);
ALTER TABLE inbound_events ADD COLUMN IF NOT EXISTS deadline_at TIMESTAMPTZ NULL;
ALTER TABLE inbound_events ADD COLUMN IF NOT EXISTS links JSONB NOT NULL DEFAULT '[]'::jsonb;

DO $$
DECLARE t TEXT;
BEGIN
  FOREACH t IN ARRAY ARRAY['permission_memory','roadblocks','task_events','memory_docs','memory_doc_versions','task_quality','task_usage'] LOOP
    EXECUTE format('ALTER TABLE %I ENABLE ROW LEVEL SECURITY', t);
    EXECUTE format('ALTER TABLE %I FORCE ROW LEVEL SECURITY', t);
    EXECUTE format('DROP POLICY IF EXISTS %I ON %I', t || '_user_policy', t);
    EXECUTE format('CREATE POLICY %I ON %I FOR ALL USING (auth.uid() = user_id) WITH CHECK (auth.uid() = user_id)', t || '_user_policy', t);
  END LOOP;
END $$;
