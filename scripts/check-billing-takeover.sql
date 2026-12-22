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
       (SELECT count(*) FROM task_billing_deliveries WHERE delivered_at = 0 OR suppress_log) AS pending_or_suppressed
FROM logs;

SELECT to_timestamp(period_start)::date AS month_start, status,
       count(*) AS scopes, count(*) FILTER (WHERE detail = 'source logs cleaned') AS cleaned,
       count(*) FILTER (WHERE detail = 'source log write failed; verification required') AS write_failed,
       count(*) FILTER (WHERE detail = 'source revision unavailable; verification required') AS revision_failed
FROM billing_statement_retentions GROUP BY period_start, status ORDER BY period_start, status;
COMMIT;
