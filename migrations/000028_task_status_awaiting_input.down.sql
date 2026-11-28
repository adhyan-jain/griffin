-- 000028: PostgreSQL cannot drop an enum value; tasks in this state are moved back to QUEUED so nothing is stranded.
UPDATE tasks SET status = 'QUEUED', updated_at = NOW() WHERE status = 'BLOCKED_AWAITING_INPUT';
