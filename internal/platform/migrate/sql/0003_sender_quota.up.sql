-- B: per-sender daily quota reservation.
--
-- detailed-design/sender-transport.md §4 reserves quota transactionally before
-- a send and releases it on a retryable failure. The DDL only carried
-- sender.daily_limit; these columns add the mutable per-day counter the worker
-- increments under a row lock and resets on the UTC day boundary (SND8).
ALTER TABLE sender ADD COLUMN used_today INTEGER NOT NULL DEFAULT 0;
ALTER TABLE sender ADD COLUMN reset_at TEXT;
