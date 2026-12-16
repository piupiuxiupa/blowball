-- Message write throughput probe for candidate B (messages.user_id populated).
-- psql variable: :write_rows

INSERT INTO messages (
    session_id, user_id, msg_time, agent, msg_index, role, event_type, content,
    trace_id, update_time
)
SELECT
    '20000000-0000-0000-0000-' || lpad(((g % 100) + 1)::text, 12, '0'),
    '10000000-0000-0000-0000-000000000001',
    TIMESTAMPTZ '2026-01-02 00:00:00+00' + (g * interval '1 millisecond'),
    'user', 10000 + g, 'user', 'message',
    'write_benchmark ' || g || ' common 报告 quarterly report 季度报告 SearchSessionContent filler text 内容',
    '00000000-0000-0000-0000-' || lpad((900000000 + g)::text, 12, '0'),
    TIMESTAMPTZ '2026-01-02 00:00:00+00' + (g * interval '1 millisecond')
FROM generate_series(1, :write_rows) AS g;