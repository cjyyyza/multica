CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_workspace_external_identity_bind_token_service_token
    ON workspace_external_identity_bind_token (workspace_id, service_token_id)
    WHERE redeemed_at IS NULL;
