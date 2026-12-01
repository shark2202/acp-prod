-- W8: dual-read secret rotation bookkeeping.
--
-- secret_prev_ref already holds the previous secret reference. These columns
-- record when the rotation happened and the instant the previous secret stops
-- being accepted, so verification can accept new-or-old inside the grace window
-- and new-only afterwards (detailed-design/webhook-matcher.md W8).
ALTER TABLE webhook_endpoint ADD COLUMN secret_rotated_at TEXT;
ALTER TABLE webhook_endpoint ADD COLUMN secret_prev_until TEXT;
