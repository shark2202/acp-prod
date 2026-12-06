-- FR-SEN14: store only a SHA-256 digest plus a small lookup prefix for reply
-- tokens. Legacy rows keep a NULL token_hash and their plaintext token, so the
-- migration is safe on a populated database and the Kernel can dual-read them;
-- every new escalation sets hash+prefix and leaves token empty.
ALTER TABLE escalation ADD COLUMN token_hash TEXT;
ALTER TABLE escalation ADD COLUMN token_prefix TEXT NOT NULL DEFAULT '';

CREATE INDEX idx_escalation_token_hash ON escalation (token_hash);
