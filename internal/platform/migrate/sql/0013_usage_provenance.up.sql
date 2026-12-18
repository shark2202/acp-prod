-- Distinguish "agent did not report usage" from "reported zero usage", and
-- keep ACP usage_update context occupancy separate from billable tokens.
ALTER TABLE usage_record ADD COLUMN tokens_reported INTEGER NOT NULL DEFAULT 0;
ALTER TABLE usage_record ADD COLUMN cached_input_tokens INTEGER NOT NULL DEFAULT 0;
ALTER TABLE usage_record ADD COLUMN context_tokens INTEGER;
ALTER TABLE usage_record ADD COLUMN context_reported INTEGER NOT NULL DEFAULT 0;
ALTER TABLE usage_record ADD COLUMN model TEXT;
ALTER TABLE usage_record ADD COLUMN provider TEXT;
