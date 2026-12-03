DROP INDEX IF EXISTS idx_mcp_token_hash;
ALTER TABLE mcp_token DROP COLUMN prefix;
ALTER TABLE mcp_token DROP COLUMN token_hash;
