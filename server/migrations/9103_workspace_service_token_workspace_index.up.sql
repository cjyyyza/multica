CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_workspace_service_token_workspace_created
    ON workspace_service_token (workspace_id, created_at DESC);
