-- Deterministic phase 0 MySQL data set.
-- Uses @messages / @sessions set by run.sh. Distribution is identical to
-- postgres/seed.sql: 50 messages per session, user 1 owns 40% of sessions,
-- users 2..6 own 15/10/8/5/4%, remaining sessions spread over users 7..100.
-- Content token derivation uses the same seed (20261216) and md5 formulas.

SET time_zone = '+00:00';
SET @messages = @MESSAGES@;
SET @sessions = @SESSIONS@;

INSERT INTO sessions (session_id, user_id, trace_id, update_time, create_time)
WITH base AS (
    SELECT a.d + 10 * b.d + 100 * c.d + 1000 * d.d + 10000 * e.d + 1 AS n
    FROM (SELECT 0 d UNION ALL SELECT 1 UNION ALL SELECT 2 UNION ALL SELECT 3 UNION ALL SELECT 4
          UNION ALL SELECT 5 UNION ALL SELECT 6 UNION ALL SELECT 7 UNION ALL SELECT 8 UNION ALL SELECT 9) a
    CROSS JOIN (SELECT 0 d UNION ALL SELECT 1 UNION ALL SELECT 2 UNION ALL SELECT 3 UNION ALL SELECT 4
          UNION ALL SELECT 5 UNION ALL SELECT 6 UNION ALL SELECT 7 UNION ALL SELECT 8 UNION ALL SELECT 9) b
    CROSS JOIN (SELECT 0 d UNION ALL SELECT 1 UNION ALL SELECT 2 UNION ALL SELECT 3 UNION ALL SELECT 4
          UNION ALL SELECT 5 UNION ALL SELECT 6 UNION ALL SELECT 7 UNION ALL SELECT 8 UNION ALL SELECT 9) c
    CROSS JOIN (SELECT 0 d UNION ALL SELECT 1 UNION ALL SELECT 2 UNION ALL SELECT 3 UNION ALL SELECT 4
          UNION ALL SELECT 5 UNION ALL SELECT 6 UNION ALL SELECT 7 UNION ALL SELECT 8 UNION ALL SELECT 9) d
    CROSS JOIN (SELECT 0 d UNION ALL SELECT 1 UNION ALL SELECT 2 UNION ALL SELECT 3 UNION ALL SELECT 4
          UNION ALL SELECT 5 UNION ALL SELECT 6 UNION ALL SELECT 7 UNION ALL SELECT 8 UNION ALL SELECT 9) e
)
SELECT
    CONCAT('20000000-0000-0000-0000-', LPAD(b.n, 12, '0')),
    CONCAT('10000000-0000-0000-0000-', LPAD(
        CASE
            WHEN b.n <= 8000 THEN 1
            WHEN b.n <= 11000 THEN 2
            WHEN b.n <= 13000 THEN 3
            WHEN b.n <= 14600 THEN 4
            WHEN b.n <= 15600 THEN 5
            WHEN b.n <= 16400 THEN 6
            ELSE 7 + ((b.n - 16401) % 94)
        END, 12, '0')),
    CONCAT('00000000-0000-0000-0000-', LPAD(b.n, 12, '0')),
    TIMESTAMPADD(SECOND, b.n * 50, TIMESTAMP('2026-01-01 00:00:00')),
    TIMESTAMPADD(SECOND, (b.n - 1) * 50, TIMESTAMP('2026-01-01 00:00:00'))
FROM base b
WHERE b.n <= @sessions;

INSERT INTO titles (session_id, title, trace_id, update_time, create_time)
SELECT
    session_id,
    CONCAT('Session ', LPAD(CAST(CAST(SUBSTRING(session_id, 25) AS UNSIGNED) AS CHAR), 5, '0')),
    trace_id,
    update_time,
    create_time
FROM sessions;

INSERT INTO messages (
    id, session_id, msg_time, agent, msg_index, role, event_type,
    content, trace_id, update_time, run_id, agent_instance_id
)
WITH base AS (
    SELECT
        a.d + 10 * b.d + 100 * c.d + 1000 * d.d + 10000 * e.d + 100000 * f.d + 1 AS n
    FROM (SELECT 0 d UNION ALL SELECT 1 UNION ALL SELECT 2 UNION ALL SELECT 3 UNION ALL SELECT 4
          UNION ALL SELECT 5 UNION ALL SELECT 6 UNION ALL SELECT 7 UNION ALL SELECT 8 UNION ALL SELECT 9) a
    CROSS JOIN (SELECT 0 d UNION ALL SELECT 1 UNION ALL SELECT 2 UNION ALL SELECT 3 UNION ALL SELECT 4
          UNION ALL SELECT 5 UNION ALL SELECT 6 UNION ALL SELECT 7 UNION ALL SELECT 8 UNION ALL SELECT 9) b
    CROSS JOIN (SELECT 0 d UNION ALL SELECT 1 UNION ALL SELECT 2 UNION ALL SELECT 3 UNION ALL SELECT 4
          UNION ALL SELECT 5 UNION ALL SELECT 6 UNION ALL SELECT 7 UNION ALL SELECT 8 UNION ALL SELECT 9) c
    CROSS JOIN (SELECT 0 d UNION ALL SELECT 1 UNION ALL SELECT 2 UNION ALL SELECT 3 UNION ALL SELECT 4
          UNION ALL SELECT 5 UNION ALL SELECT 6 UNION ALL SELECT 7 UNION ALL SELECT 8 UNION ALL SELECT 9) d
    CROSS JOIN (SELECT 0 d UNION ALL SELECT 1 UNION ALL SELECT 2 UNION ALL SELECT 3 UNION ALL SELECT 4
          UNION ALL SELECT 5 UNION ALL SELECT 6 UNION ALL SELECT 7 UNION ALL SELECT 8 UNION ALL SELECT 9) e
    CROSS JOIN (SELECT 0 d UNION ALL SELECT 1 UNION ALL SELECT 2 UNION ALL SELECT 3 UNION ALL SELECT 4
          UNION ALL SELECT 5 UNION ALL SELECT 6 UNION ALL SELECT 7 UNION ALL SELECT 8 UNION ALL SELECT 9) f
),
numbered AS (
    SELECT
        b.n AS n,
        FLOOR((b.n - 1) / 50) + 1 AS s,
        MOD(b.n - 1, 50) AS msg_index,
        MOD(b.n - 1, 50) + 1 AS p
    FROM base b
    WHERE b.n <= @messages
),
classified AS (
    SELECT
        b.*,
        CASE
            WHEN MOD(b.p, 10) = 0 THEN
                CASE WHEN MOD(b.p, 40) = 30 THEN 'Chongzhi' ELSE 'Confucius' END
            WHEN MOD(b.p, 2) = 1 THEN 'user'
            ELSE 'Confucius'
        END AS agent,
        CASE
            WHEN MOD(b.p, 10) = 0 THEN
                CASE WHEN MOD(b.p, 40) = 0 THEN 'tool' ELSE 'assistant' END
            WHEN MOD(b.p, 2) = 1 THEN 'user'
            ELSE 'assistant'
        END AS role,
        CASE
            WHEN MOD(b.p, 10) = 0 THEN
                CASE MOD(b.p, 40)
                    WHEN 0 THEN 'tool_result'
                    WHEN 10 THEN 'reasoning'
                    WHEN 20 THEN 'agent_start'
                    ELSE 'message'
                END
            WHEN MOD(b.p, 2) = 1 THEN 'message'
            ELSE CASE WHEN MOD(b.p, 4) = 0 THEN 'message' ELSE 'token' END
        END AS event_type,
        CASE
            WHEN MOD(b.p, 40) = 30 THEN CONCAT('run-', LPAD(CAST(b.n AS CHAR), 20, '0'))
            ELSE NULL
        END AS run_id,
        CASE
            WHEN MOD(b.p, 40) = 30 THEN CONCAT('inst-', LPAD(CAST(MOD(b.s, 99999) AS CHAR), 19, '0'))
            ELSE NULL
        END AS agent_instance_id,
        CONCAT(
            'record ', b.n, ' session ', b.s, ' ',
            SUBSTRING(MD5(CONCAT('20261216:', b.n)), 1, 24), ' ',
            CASE WHEN MOD(b.n, 3) = 0 THEN 'common 报告 常规 ' ELSE 'ordinary 普通 记录 ' END,
            CASE WHEN MOD(b.n, 53) = 0 THEN '季度报告 ' ELSE '' END,
            CASE WHEN MOD(b.n, 71) = 0 THEN 'quarterly report ' ELSE '' END,
            CASE WHEN MOD(b.n, 89) = 0 THEN 'SearchSessionContent ' ELSE '' END,
            SUBSTRING(MD5(CONCAT('20261216x:', b.n)), 1, 24),
            CASE WHEN MOD(b.p, 10) = 0 THEN ' tool_payload {"kind":"ignored"}'
                 ELSE ' filler text 内容 说明' END
        ) AS content
    FROM numbered b
)
SELECT
    c.n,
    CONCAT('20000000-0000-0000-0000-', LPAD(c.s, 12, '0')),
    TIMESTAMPADD(SECOND, c.n, TIMESTAMP('2026-01-01 00:00:00')),
    c.agent,
    c.msg_index,
    c.role,
    c.event_type,
    c.content,
    CONCAT('00000000-0000-0000-0000-', LPAD(c.n, 12, '0')),
    TIMESTAMPADD(SECOND, c.n, TIMESTAMP('2026-01-01 00:00:00')),
    c.run_id,
    c.agent_instance_id
FROM classified c;