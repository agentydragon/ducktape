-- pg_stat_statements keeps one set of counters per statement, so WAL from a statement
-- that writes several tables can't be split: label it with all of them. Match writes at
-- a statement or CTE boundary, including the main DML after WITH. Writes made by
-- triggers, foreign-key cascades and called functions count under the calling statement.
WITH statements AS (
    SELECT d.datname, s.wal_bytes, s.wal_fpi, s.calls, s.rows, lower(left(s.query, 4096)) AS query
    FROM pg_stat_statements AS s
    JOIN pg_catalog.pg_database AS d ON d.oid = s.dbid
    WHERE s.toplevel
), labeled AS (
    SELECT datname, wal_bytes, wal_fpi, calls, rows, COALESCE(
        (SELECT string_agg(name, ' + ' ORDER BY name)
         FROM (SELECT DISTINCT COALESCE(nullif(target[1], 'public') || '.', '') || target[2] AS name
               FROM regexp_matches(query, '(?x)
                   (?:^|[()]) \s*
                   (?:(?:insert|merge)\s+into | update | delete\s+from) \s+
                   (?:only\s+)? (?:"?([a-z_][a-z0-9_$]*)"?\.)? "?([a-z_][a-z0-9_$]*)"? (?=\s|[()]|$)
               ', 'g') AS target) AS written),
        -- A writer function's own statements appear only under the calling SELECT.
        (SELECT COALESCE(nullif(called[1], 'public') || '.', '') || called[2] || '()'
         FROM regexp_match(query, '^\s*select\s+(?:"?([a-z_][a-z0-9_$]*)"?\.)?"?([a-z_][a-z0-9_$]*)"?\s*\(') AS called
         WHERE called[1] IS DISTINCT FROM 'pg_catalog'
           AND called[2] NOT IN (SELECT word FROM pg_catalog.pg_get_keywords())
           AND NOT EXISTS (SELECT FROM pg_catalog.pg_proc AS p
                           WHERE p.proname = called[2] AND p.pronamespace = 'pg_catalog'::regnamespace)),
        'other') AS tables
    FROM statements
)
SELECT datname, tables,
       sum(wal_bytes)::bigint AS bytes_total,
       sum(wal_fpi)::bigint AS fpi_total,
       sum(calls)::bigint AS calls_total,
       sum(rows)::bigint AS rows_total
FROM labeled
GROUP BY datname, tables
