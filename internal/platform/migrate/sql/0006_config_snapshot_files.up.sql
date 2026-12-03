-- Durable config generation history: config_snapshot already carries the
-- generation metadata, so the raw document bundle (path -> UTF-8 text) is
-- stored beside it. Only config documents are stored; resolved secret values
-- are never written here (docs/09 §3.2).
ALTER TABLE config_snapshot ADD COLUMN files TEXT NOT NULL DEFAULT '{}';
