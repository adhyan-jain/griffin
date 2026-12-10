-- Preserve the caller's retry identity with the user turn so chat history can
-- safely resume the same task after a browser reload.
ALTER TABLE agent_turns
    ADD COLUMN idempotency_key TEXT,
    ADD CONSTRAINT agent_turns_idempotency_key_shape
        CHECK (idempotency_key IS NULL OR (role = 'user' AND length(idempotency_key) BETWEEN 1 AND 255));
