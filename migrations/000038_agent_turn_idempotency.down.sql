DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM agent_turns WHERE idempotency_key IS NOT NULL) THEN
        RAISE EXCEPTION 'retain chat retry identities before removing agent_turns.idempotency_key';
    END IF;
END $$;

ALTER TABLE agent_turns DROP CONSTRAINT agent_turns_idempotency_key_shape;
ALTER TABLE agent_turns DROP COLUMN idempotency_key;
