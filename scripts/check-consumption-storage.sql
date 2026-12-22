-- Run with psql -X -f against a read-only copy of the log database.
-- Use the deployment role. Inventory only. Never read a historical copy.
\set ON_ERROR_STOP on
BEGIN ISOLATION LEVEL REPEATABLE READ READ ONLY;
SET LOCAL lock_timeout = '500ms';
SET LOCAL statement_timeout = '30s';
SELECT current_setting('server_version') AS version, pg_is_in_recovery() AS replica,
       current_schema()='public' AND to_regclass('logs')=to_regclass('public.logs') AS schema_ok,
       to_regclass('public.logs_month_candidate') IS NOT NULL AS candidate_exists,
       to_regclass('public.logs_prior') IS NOT NULL AS prior_name_taken,
       to_regclass('public.month_archive_routes') IS NOT NULL AS has_routes;

SELECT CASE relkind WHEN 'p' THEN 'A' WHEN 'r' THEN 'B' ELSE 'unsupported' END AS layout,
       relowner=current_user::regrole AS owned, relacl IS NULL AND NOT EXISTS
         (SELECT FROM pg_attribute WHERE attrelid=c.oid AND attacl IS NOT NULL) AS private,
       pg_get_serial_sequence('public.logs','id') AS sequence_name,
       pg_get_partkeydef(c.oid) AS partition_key,
       (SELECT count(*) FROM pg_depend WHERE refclassid='pg_class'::regclass
          AND refobjid=c.oid AND deptype='n') AS dependencies,
       pg_total_relation_size(c.oid) AS parent_bytes
FROM pg_class c WHERE oid='public.logs'::regclass;
SELECT attname, format_type(atttypid,atttypmod) AS column_type, attnotnull
FROM pg_attribute WHERE attrelid='public.logs'::regclass AND attnum>0 AND NOT attisdropped ORDER BY attnum;
SELECT pg_get_indexdef(indexrelid) AS definition, indisvalid AND indisready AS ready
FROM pg_index WHERE indrelid='public.logs'::regclass;

SELECT c.relname, pg_get_expr(c.relpartbound,c.oid) AS bounds,
       c.relowner=current_user::regrole AS owned, c.relacl IS NULL AS private,
       pg_total_relation_size(c.oid) AS bytes,
       (SELECT count(*) FROM pg_index x WHERE x.indrelid=c.oid AND x.indisvalid AND x.indisready) AS ready_indexes,
       (SELECT count(*) FROM pg_index x WHERE x.indrelid='public.logs'::regclass AND NOT EXISTS
          (SELECT FROM pg_inherits i JOIN pg_index y ON y.indexrelid=i.inhrelid
           WHERE i.inhparent=x.indexrelid AND y.indrelid=c.oid AND y.indisvalid AND y.indisready)) AS missing_parent_indexes
FROM pg_inherits p JOIN pg_class c ON c.oid=p.inhrelid
WHERE p.inhparent='public.logs'::regclass ORDER BY c.relname;
SELECT to_regclass('public.logs_month_fallback') IS NOT NULL AS has_default \gset
\if :has_default
SELECT EXISTS(SELECT FROM public.logs_month_fallback) AS default_has_rows;
\endif
SELECT to_regclass('public.month_archive_routes') IS NOT NULL AS has_routes \gset
\if :has_routes
SELECT month,dataset,state,changed FROM public.month_archive_routes
WHERE dataset='logs' OR dataset LIKE 'logs.%' ORDER BY month,dataset;
\endif
ROLLBACK;
