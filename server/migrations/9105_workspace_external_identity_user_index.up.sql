CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS uq_workspace_external_identity_user
    ON workspace_external_identity (workspace_id, provider, user_id);
