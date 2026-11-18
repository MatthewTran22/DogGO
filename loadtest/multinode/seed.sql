-- Only run against this Compose project's isolated doggo_multinode database.
-- Matches the 9,000 distinct monitors used in the local k6 comparisons.
INSERT INTO users (id, email, name, monitor_limit)
VALUES ('00000000-0000-4000-8000-000000000001',
        'load-test@example.invalid', 'Local benchmark', 10000)
ON CONFLICT DO NOTHING;

INSERT INTO monitors (id, api_key, user_id, name, interval_sec, grace_period,
                      status, last_ping_at, trigger_at,
                      notify_email, notify_discord, notify_slack)
SELECT md5('monitor-' || n)::uuid, md5('key-' || n)::uuid,
       '00000000-0000-4000-8000-000000000001'::uuid,
       'local-monitor-' || n, 60, 3, 'active',
       clock_timestamp(), clock_timestamp() + interval '240 seconds',
       false, false, false
FROM generate_series(1, 9000) n
ON CONFLICT DO NOTHING;
ANALYZE monitors;
ANALYZE monitoring_runtime;
