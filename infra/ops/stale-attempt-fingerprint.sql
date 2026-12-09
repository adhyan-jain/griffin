-- Included by both the inventory and the repair. Use identical timestamp and
-- byte encodings so a review can be repeated from another operator session.
SET LOCAL TIME ZONE 'UTC';
WITH candidates AS (
    SELECT a.id, encode(sha256(convert_to(jsonb_build_array(to_jsonb(a), t.status,
               t.completed_at)::text, 'UTF8')), 'hex') AS row_hash
    FROM task_attempts a JOIN tasks t ON t.id = a.task_id
    WHERE a.status = 'RUNNING' AND t.status IN ('COMPLETED', 'FAILED', 'CANCELLED')
)
SELECT count(*) AS candidate_count,
       encode(sha256(convert_to(coalesce(string_agg(row_hash, '' ORDER BY id), ''), 'UTF8')), 'hex') AS candidate_fingerprint
FROM candidates
\gset
