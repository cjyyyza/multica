CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_requirement_event_workspace_seq
    ON requirement_event (workspace_id, seq ASC);
