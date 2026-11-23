\set ON_ERROR_STOP on
BEGIN;
INSERT INTO users (id, email, name, monitor_limit)
VALUES ('00000000-0000-4000-8000-000000000003',
        'staging-smoke@example.invalid', 'Remote staging smoke test', 10)
ON CONFLICT DO NOTHING;
INSERT INTO monitors (id, user_id, name, interval_sec, grace_period,
                      notify_email, notify_discord, notify_slack)
VALUES ('00000000-0000-4000-8000-000000000003',
        '00000000-0000-4000-8000-000000000003',
        'node1-staging-to-mac-db', 60, 3, false, false, false)
ON CONFLICT DO NOTHING;
COMMIT;
-- Do not print the generated API key. A real staging heartbeat must change
-- last_ping_at; this fixture never fabricates heartbeat or recovery evidence.
SELECT id, name, status, last_ping_at FROM monitors
WHERE id='00000000-0000-4000-8000-000000000003';
