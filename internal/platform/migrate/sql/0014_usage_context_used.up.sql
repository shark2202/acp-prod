-- Context occupancy used (ACP usage_update "used") is reported separately from
-- the context size/limit; /v1/usage exposes context_used + context_size so both
-- read surfaces share one naming contract.
ALTER TABLE usage_record ADD COLUMN context_used INTEGER;
