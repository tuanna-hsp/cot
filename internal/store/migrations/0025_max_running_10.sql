-- The default cap per user went from 4 to 10. Users still on the old default
-- move with it.
UPDATE users SET max_running_sandboxes = 10 WHERE max_running_sandboxes = 4;
