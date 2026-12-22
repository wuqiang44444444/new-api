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
-- Original funding events only. Their posting day is independent of the V2 completion day.
SELECT type, count(*) AS events, sum(quota::bigint) AS quota
FROM logs
WHERE created_at >= :lo AND created_at < :hi AND type IN (2, 6) AND user_id > 0
  AND NOT (type = 2 AND coalesce(token_id, 0) = 0 AND coalesce(token_name, '') IN ('Model test', '模型测试')
           AND coalesce(content, '') = coalesce(token_name, ''))
GROUP BY type ORDER BY type;
COMMIT;
