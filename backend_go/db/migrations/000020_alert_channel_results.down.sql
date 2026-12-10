-- channels_completed was kept up to date alongside channel_results, so older
-- workers still know which channels were sent; only the non-sent outcomes are
-- lost.
ALTER TABLE alert_queue DROP CONSTRAINT alert_queue_status_check;
ALTER TABLE alert_queue
    ADD CONSTRAINT alert_queue_status_check CHECK (status IN ('pending', 'processing', 'completed', 'failed'));

ALTER TABLE alert_history DROP COLUMN channel_results;
ALTER TABLE alert_queue DROP COLUMN channel_results;

DROP DOMAIN channel_results;
