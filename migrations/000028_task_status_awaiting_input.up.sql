-- 000028: a task can stop and ask the owner a question mid-flight (ADR-147). ADD VALUE must commit
-- before the value is used, so it lives alone in this migration.
ALTER TYPE task_status ADD VALUE IF NOT EXISTS 'BLOCKED_AWAITING_INPUT';
