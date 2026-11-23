-- The old authenticator folds all subjects to lowercase. Rolling back with
-- case-sensitive bindings or links could associate different upstream users.
DO $$
BEGIN
    LOCK TABLE workspace_service_token, workspace_external_identity_bind_token,
        workspace_external_identity IN ACCESS EXCLUSIVE MODE;
    IF EXISTS (
        SELECT 1 FROM workspace_external_identity
        WHERE previous_external_id IS NOT NULL OR external_id <> lower(external_id)
           OR (provider <> 'popo' AND external_id !~ '^[0-9]+$')
    ) OR EXISTS (
        SELECT 1 FROM workspace_external_identity_bind_token
        WHERE external_id <> lower(external_id)
           OR (provider <> 'popo' AND external_id !~ '^[0-9]+$' AND redeemed_at IS NULL AND expires_at > now())
    ) THEN
        RAISE EXCEPTION 'cannot restore case-folded identity semantics while exact-case bindings or incompatible link records exist';
    END IF;

    ALTER TABLE workspace_external_identity
        DROP CONSTRAINT workspace_external_identity_subject_present,
        ALTER COLUMN external_id SET NOT NULL,
        DROP COLUMN previous_external_id,
        DROP CONSTRAINT workspace_external_identity_external_id_check,
        ADD CONSTRAINT workspace_external_identity_external_id_check
            CHECK (external_id <> '' AND external_id = lower(btrim(external_id)));
    ALTER TABLE workspace_external_identity_bind_token
        DROP CONSTRAINT workspace_external_identity_bind_token_external_id_check,
        ADD CONSTRAINT workspace_external_identity_bind_token_external_id_check
            CHECK (external_id <> '' AND external_id = lower(btrim(external_id)));
    ALTER TABLE workspace_service_token ALTER COLUMN scopes SET DEFAULT ARRAY[
        'identities:bind', 'identities:read', 'agents:read', 'requirements:read', 'requirements:write', 'events:read'
    ]::text[];
END $$;
