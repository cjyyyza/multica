CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS uq_workspace_external_identity_bind_token_hash
    ON workspace_external_identity_bind_token (token_hash);
