-- Deterministic phase 0 data set.
--
-- Required psql variables: :messages (count), :sessions (count = ceil(messages/50)).
-- Distribution (fixed, independent of the database):
--   * 50 messages per session.
--   * User 1 (index 0) owns 40% of sessions (8,000 of 20,000 at full scale).
--   * Users 2..6 own 15%, 10%, 8%, 5%, 4%; the remaining 8% is spread over
--     users 7..100 round-robin.
--   * Every 10th message in a session is non-searchable (tool / reasoning /
--     lifecycle / sub-agent), exercising the exclusion filters.
--   * Content includes deterministic Chinese, English, code-identifier and
--     common-word tokens derived from the seed 20261216.
--
-- At full scale: 1,000,000 messages, 20,000 sessions, ~150-200 byte bodies.

\set ON_ERROR_STOP on

BEGIN;

INSERT INTO sessions (session_id, user_id, trace_id, update_time, create_time)
SELECT
    '20000000-0000-0000-0000-' || lpad(g.s::text, 12, '0'),
    '10000000-0000-0000-0000-' || lpad((
        CASE
            WHEN g.s <= 8000 THEN 0
            WHEN g.s <= 11000 THEN 1
            WHEN g.s <= 13000 THEN 2
            WHEN g.s <= 14600 THEN 3
            WHEN g.s <= 15600 THEN 4
            WHEN g.s <= 16400 THEN 5
            ELSE 6 + ((g.s - 16401) % 94)
        END + 1
    )::text, 12, '0'),
    '00000000-0000-0000-0000-' || lpad(g.s::text, 12, '0'),
    TIMESTAMPTZ '2026-01-01 00:00:00+00' + (g.s * interval '50 seconds'),
    TIMESTAMPTZ '2026-01-01 00:00:00+00' + ((g.s - 1) * interval '50 seconds')
FROM generate_series(1, :sessions) AS g(s);

INSERT INTO titles (session_id, title, trace_id, update_time, create_time)
SELECT
    session_id,
    'Session ' || lpad(substring(session_id from 25), 5, '0'),
    trace_id,
    update_time,
    create_time
FROM sessions;

WITH base AS (
    SELECT
        g.n::bigint AS n,
        ((g.n - 1) / 50 + 1)::int AS s,
        ((g.n - 1) % 50)::int AS msg_index,
        ((g.n - 1) % 50 + 1)::int AS p
    FROM generate_series(1, :messages) AS g(n)
),
classified AS (
    SELECT
        b.*,
        CASE
            WHEN b.p % 10 = 0 THEN
                CASE b.p % 40
                    WHEN 30 THEN 'Chongzhi'
                    ELSE 'Confucius'
                END
            WHEN b.p % 2 = 1 THEN 'user'
            ELSE 'Confucius'
        END AS agent,
        CASE
            WHEN b.p % 10 = 0 THEN
                CASE WHEN b.p % 40 = 0 THEN 'tool' ELSE 'assistant' END
            WHEN b.p % 2 = 1 THEN 'user'
            ELSE 'assistant'
        END AS role,
        CASE
            WHEN b.p % 10 = 0 THEN
                CASE b.p % 40
                    WHEN 0 THEN 'tool_result'
                    WHEN 10 THEN 'reasoning'
                    WHEN 20 THEN 'agent_start'
                    ELSE 'message'
                END
            WHEN b.p % 2 = 1 THEN 'message'
            ELSE CASE WHEN b.p % 4 = 0 THEN 'message' ELSE 'token' END
        END AS event_type,
        CASE
            WHEN b.p % 40 = 30 THEN 'run-' || lpad(b.n::text, 20, '0')
            ELSE NULL
        END AS run_id,
        CASE
            WHEN b.p % 40 = 30 THEN 'inst-' || lpad((b.s % 99999)::text, 19, '0')
            ELSE NULL
        END AS agent_instance_id,
        'record ' || b.n || ' session ' || b.s || ' ' ||
        substr(md5('20261216:' || b.n::text), 1, 24) || ' ' ||
        CASE WHEN b.n % 3 = 0 THEN 'common 报告 常规 ' ELSE 'ordinary 普通 记录 ' END ||
        CASE WHEN b.n % 53 = 0 THEN '季度报告 ' ELSE '' END ||
        CASE WHEN b.n % 71 = 0 THEN 'quarterly report ' ELSE '' END ||
        CASE WHEN b.n % 89 = 0 THEN 'SearchSessionContent ' ELSE '' END ||
        substr(md5('20261216x:' || b.n::text), 1, 24) ||
        CASE WHEN b.p % 10 = 0 THEN ' tool_payload {"kind":"ignored"}'
             ELSE ' filler text 内容 说明' END AS content
    FROM base b
)
INSERT INTO messages (
    id, session_id, msg_time, agent, msg_index, role, event_type,
    content, trace_id, update_time, run_id, agent_instance_id
)
SELECT
    c.n,
    '20000000-0000-0000-0000-' || lpad(c.s::text, 12, '0'),
    TIMESTAMPTZ '2026-01-01 00:00:00+00' + (c.n * interval '1 second'),
    c.agent,
    c.msg_index,
    c.role,
    c.event_type,
    c.content,
    '00000000-0000-0000-0000-' || lpad(c.n::text, 12, '0'),
    TIMESTAMPTZ '2026-01-01 00:00:00+00' + (c.n * interval '1 second'),
    c.run_id,
    c.agent_instance_id
FROM classified c;

SELECT setval(
    pg_get_serial_sequence('messages', 'id'),
    COALESCE((SELECT MAX(id) FROM messages), 1),
    true
);

COMMIT;