CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_workspace_external_identity_bind_token_rate_limit
    ON workspace_external_identity_bind_token (workspace_id, provider, external_id, created_at DESC);
