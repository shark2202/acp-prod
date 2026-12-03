-- MCP token lifecycle: store only the SHA-256 hash plus a display prefix.
-- Legacy rows keep NULL hash (partial unique index below), so the migration is
-- safe on a populated database; every new token always sets both columns.
ALTER TABLE mcp_token ADD COLUMN token_hash TEXT;
ALTER TABLE mcp_token ADD COLUMN prefix TEXT NOT NULL DEFAULT '';

CREATE UNIQUE INDEX idx_mcp_token_hash ON mcp_token (token_hash)
  WHERE token_hash IS NOT NULL;
