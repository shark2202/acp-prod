-- D3/FR-ENV4: bounded, structured audit detail. Existing rows keep NULL, so
-- readers COALESCE to ''. Config export/apply store operator, source/target
-- environment and a diff summary here; secret values are never included.
ALTER TABLE audit_log ADD COLUMN detail TEXT;
