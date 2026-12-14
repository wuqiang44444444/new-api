-- PostgreSQL. Run with psql -X -f scripts/check-billing-takeover.sql on a local copy.
-- Inventory only. A positive match establishes neither delivery nor coverage.
\set ON_ERROR_STOP on
BEGIN ISOLATION LEVEL REPEATABLE READ READ ONLY;
SET LOCAL TIME ZONE 'Asia/Shanghai';
SET LOCAL lock_timeout = '500ms';
SET LOCAL statement_timeout = '30s';

SELECT m.generation, m.enabled, coalesce(m.reason = 'gateway:statement-pause-v1', false) AS gateway_owner,
       to_timestamp(a.created_at) AS recorded_start,
       CASE WHEN m.id IS NULL OR m.enabled IS NULL THEN 'missing_maintenance'
            WHEN NOT m.enabled THEN 'not_in_maintenance'
            WHEN m.reason IS DISTINCT FROM 'gateway:statement-pause-v1' THEN 'other_owner'
            WHEN coalesce(a.created_at, 0) <= 0 THEN 'missing_audit'
            ELSE 'needs_source_review' END AS handoff
FROM (VALUES (1)) AS expected(id)
LEFT JOIN billing_statement_maintenance m ON m.id = expected.id
LEFT JOIN billing_statement_audits a ON a.idempotency_key = 'statement-pause:' || m.generation::text
  AND a.action = 'maintenance_begin' AND a.actor_id = 0 AND a.reason = m.reason;

SELECT to_timestamp(min(created_at)) AS first_log, to_timestamp(max(created_at)) AS last_log,
       (SELECT count(*) FROM tasks) AS tasks,
       (SELECT count(*) FROM task_billing_deliveries) AS deliveries,
       (SELECT count(*) FROM task_billing_deliveries WHERE delivered_at = 0 OR suppress_log) AS pending_or_suppressed,
       (SELECT count(*) FROM billing_statement_versions WHERE status = 'confirmed') AS confirmed_versions,
       (SELECT count(*) FROM billing_statement_artifacts WHERE NOT staged) AS retained_artifacts
FROM logs;

SELECT to_timestamp(period_start)::date AS month_start, status,
       count(*) AS scopes, count(*) FILTER (WHERE detail = 'source logs cleaned') AS cleaned,
       count(*) FILTER (WHERE detail = 'source log write failed; verification required') AS write_failed,
       count(*) FILTER (WHERE detail = 'source revision unavailable; verification required') AS revision_failed
FROM billing_statement_retentions GROUP BY period_start, status ORDER BY period_start, status;

-- List missing days separately from days with a published empty batch.
WITH calendar AS (
    SELECT generate_series(min(start), max(start), 86400) AS day_start FROM billing_report_heads
)
SELECT to_timestamp(c.day_start)::date AS report_day,
       CASE WHEN h.start IS NULL THEN 'missing'
            WHEN g.id IS NULL THEN 'invalid_pointer'
            WHEN g.historical_source = 'unavailable' THEN 'unavailable'
            WHEN g.incomplete THEN 'incomplete'
            WHEN g.rows = 0 THEN 'empty_unverified'
            ELSE 'published_unverified' END AS coverage, g.rows AS report_rows
FROM calendar c LEFT JOIN billing_report_heads h ON h.start = c.day_start
LEFT JOIN billing_report_generations g ON g.id = h.generation AND g.start = h.start AND g.published
ORDER BY c.day_start;
COMMIT;
