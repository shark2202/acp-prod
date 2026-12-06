DROP INDEX IF EXISTS idx_escalation_token_hash;
ALTER TABLE escalation DROP COLUMN token_prefix;
ALTER TABLE escalation DROP COLUMN token_hash;
