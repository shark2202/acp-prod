-- P3: soft-delete agents while preserving agent_session history (FK).
ALTER TABLE agent ADD COLUMN deleted_at TEXT;
