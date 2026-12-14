-- PostgreSQL only. psql -X -v report_day=YYYY-MM-DD -f scripts/check-billing-day.sql
-- Run against a local development copy. No row payloads or customer IDs leave the DB.
\set ON_ERROR_STOP on
BEGIN ISOLATION LEVEL REPEATABLE READ READ ONLY;
SET LOCAL TIME ZONE 'Asia/Shanghai';
SET LOCAL lock_timeout = '500ms';
SET LOCAL statement_timeout = '90s';
SELECT extract(epoch FROM :'report_day'::date::timestamptz)::bigint AS lo,
       extract(epoch FROM (:'report_day'::date + 1)::timestamptz)::bigint AS hi
\gset
WITH current_day AS (
    SELECT g.id, g.rows, g.incomplete, g.historical_source, g.issue_rows
    FROM billing_report_heads h JOIN billing_report_generations g ON g.id = h.generation
    WHERE h.start = :lo AND g.start = h.start AND g.published
), source AS (
    SELECT id, user_id, token_id, channel_id, created_at, type, request_id,
           CASE WHEN type = 6 THEN -quota::bigint ELSE quota END AS amount
    FROM logs
    WHERE created_at >= :lo AND created_at < :hi AND type IN (2, 6) AND user_id > 0
      AND NOT (type = 2 AND coalesce(token_id, 0) = 0 AND coalesce(token_name, '') IN ('Model test', '模型测试')
               AND coalesce(content, '') = coalesce(token_name, ''))
), published AS (
    SELECT source_id, user_id, token_id, channel_id, created_at, log_type, request_id, customer_charge
    FROM billing_report_lines
    WHERE generation = (SELECT id FROM current_day) AND fund_group <> ''
), compared AS (
    SELECT s.type, s.amount, p.log_type, p.customer_charge, s.id, p.source_id,
           (s.user_id, coalesce(s.token_id, 0), coalesce(s.channel_id, 0), s.created_at, s.type, coalesce(s.request_id, ''), s.amount)
           IS DISTINCT FROM
           (p.user_id, p.token_id, p.channel_id, p.created_at, p.log_type, p.request_id, p.customer_charge) AS changed
    FROM source s FULL JOIN published p ON p.source_id = s.id
)
SELECT :'report_day' AS day, (SELECT count(*) FROM current_day) AS heads,
       (SELECT incomplete FROM current_day) AS incomplete,
       (SELECT historical_source = 'unavailable' FROM current_day) AS unavailable,
       (SELECT issue_rows FROM current_day) AS replay_issues,
       count(*) FILTER (WHERE type = 2) AS debits, count(*) FILTER (WHERE type = 6) AS refunds,
       coalesce(sum(amount) FILTER (WHERE type = 2), 0) AS gross,
       coalesce(-sum(amount) FILTER (WHERE type = 6), 0) AS returned,
       count(*) FILTER (WHERE source_id IS NULL) AS missing_projection,
       count(*) FILTER (WHERE id IS NULL) AS missing_source,
       count(*) FILTER (WHERE changed AND id IS NOT NULL AND source_id IS NOT NULL) AS mismatches
FROM compared;
COMMIT;
