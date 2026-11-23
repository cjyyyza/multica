CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS uq_workspace_service_token_hash
    ON workspace_service_token (token_hash);
