DROP TABLE IF EXISTS genui_scope_epoch;
DROP TABLE IF EXISTS genui_handoff_ticket;
DROP TABLE IF EXISTS genui_confirmation;
DROP TABLE IF EXISTS genui_intent;
DROP TABLE IF EXISTS genui_revision;
DROP TABLE IF EXISTS genui_workbench;
ALTER TABLE approval DROP COLUMN decision_key;
ALTER TABLE approval DROP COLUMN version;
