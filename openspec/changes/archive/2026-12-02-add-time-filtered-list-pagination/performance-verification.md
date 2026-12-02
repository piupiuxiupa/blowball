# MySQL verification — 2026-12-02

Environment: Docker `mysql:8.0`, fresh `blowball_perf` schema with migrations 001–035, UTC session timezone, `ANALYZE TABLE` after loading.

Data: 20,000 ordinary sessions (2,000 titles), 5,000 scheduled tasks (500 soft-deleted), 20,000 scheduled sessions, and 32,000 scheduled runs including 12,004 for one hot task. create/update timestamps use different modulo distributions. All final query plans use the allow-listed index selected by the implementation; `rg 'Sort:|filesort|full scan' matrix_actual.out` returned no matches. COUNT plans contain no title JOIN.

| Query | Index / actual rows / total actual time |
| --- | --- |
| sessions default count | `idx_sessions_user_update`; 20,000; 6.79 ms |
| sessions default page | `idx_sessions_user_update`; 20 returned; 0.174 ms |
| sessions create range count | `idx_sessions_user_create`; 10,000; 4.26 ms |
| sessions create range page | same; 20 returned; 0.121 ms |
| sessions update one-sided count | `idx_sessions_user_update`; 15,000; 5.56 ms |
| sessions empty count/page | `idx_sessions_user_create`; 0; 0.00533 / 0.00621 ms |
| sessions offset=10000 page | `idx_sessions_user_update`; 10,020 index rows + title lookups; 23.2 ms |
| tasks default count | `idx_scheduled_tasks_owner_history`; 4,500 live; 1.75 ms |
| tasks default page | same; 20 returned; 0.0179 ms |
| tasks create range count | same; 2,250; 1.26 ms |
| tasks update one-sided count | `idx_scheduled_tasks_owner_update_history`; 2,250; 1.02 ms |
| tasks empty page | `idx_scheduled_tasks_owner_history`; 0; 0.00433 ms |
| tasks offset=4000 page | same; 4,020; 1.38 ms |
| scheduled sessions default count | `idx_scheduled_sessions_user_update`; 20,000; 7.01 ms |
| scheduled sessions create range count | `idx_scheduled_sessions_user_create`; 10,000; 4.41 ms |
| scheduled sessions task+create count | `idx_scheduled_sessions_task_created`; 4; 0.0112 ms |
| scheduled sessions task+update page | `idx_scheduled_sessions_task_updated`; 4; 0.0128 ms |
| scheduled sessions empty page | `idx_scheduled_sessions_user_create`; 0; 0.00767 ms |
| scheduled sessions offset=10000 page | `idx_scheduled_sessions_user_update`; 10,020; 3.24 ms |
| runs default count (hot task) | `idx_scheduled_task_history`; 12,004; 6.53 ms |
| runs default page | same; 20 returned; 0.504 ms |
| runs scheduled_for range count/page | same; 2; 0.0208 / 0.0373 ms |
| runs empty page | same; 0; 0.00588 ms |
| runs offset=10000 page | same; 10,020; 11.0 ms |

The initial unhinted plans selected alternate covering indexes for some counts and the slot unique key for run pages. The final store SQL therefore uses fixed `USE INDEX` names chosen only from the server-side field/task mapping. This is why migration 035 must precede Scheduler/API rollout. Deep offsets still read `offset + limit` entries as accepted by the design; no cursor pagination is introduced.
