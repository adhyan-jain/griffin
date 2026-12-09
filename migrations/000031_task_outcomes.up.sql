ALTER TABLE tasks ADD COLUMN deadline_at timestamptz,
                  ADD COLUMN waiting_reason text,
                  ADD COLUMN outcome text CHECK (outcome IN ('verified','confirmed_empty','partial','blocked','failed','externally_unknown'));
CREATE INDEX tasks_dispatch_deadline ON tasks(deadline_at) WHERE deadline_at IS NOT NULL AND status IN ('QUEUED','RUNNING');
CREATE UNIQUE INDEX tasks_phone_launch_key ON tasks(user_id,idempotency_key)
WHERE input_payload->>'kind'='phone_app_launch' AND idempotency_key IS NOT NULL;
