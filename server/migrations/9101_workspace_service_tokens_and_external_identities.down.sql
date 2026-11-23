ALTER TABLE requirement_event
    DROP COLUMN IF EXISTS seq;

DROP TABLE IF EXISTS workspace_external_identity_bind_token;
DROP TABLE IF EXISTS workspace_external_identity;
DROP TABLE IF EXISTS workspace_service_token;
