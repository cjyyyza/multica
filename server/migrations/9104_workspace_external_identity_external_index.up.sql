CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS uq_workspace_external_identity_external
    ON workspace_external_identity (workspace_id, provider, external_id);
