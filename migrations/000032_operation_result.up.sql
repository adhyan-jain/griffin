-- The occurrence ledger already has owner RLS and the unique local-day run key.
ALTER TABLE scheduled_operations ADD COLUMN result jsonb;
