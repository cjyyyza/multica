-- Only the POPO adapter has a known case-insensitive account contract. Numeric
-- IDs also survived the original case folding. Every other old binding needs
-- a fresh confirmation. Preserve the original row and folded value; a NULL
-- active subject releases the external ID while retaining the member's slot.
ALTER TABLE workspace_external_identity
    DROP CONSTRAINT workspace_external_identity_external_id_check,
    ADD CONSTRAINT workspace_external_identity_external_id_check
        CHECK (external_id <> '' AND external_id = btrim(external_id)),
    ALTER COLUMN external_id DROP NOT NULL,
    ADD COLUMN previous_external_id TEXT,
    ADD CONSTRAINT workspace_external_identity_subject_present
        CHECK (external_id IS NOT NULL OR previous_external_id IS NOT NULL);
ALTER TABLE workspace_external_identity_bind_token
    DROP CONSTRAINT workspace_external_identity_bind_token_external_id_check,
    ADD CONSTRAINT workspace_external_identity_bind_token_external_id_check
        CHECK (external_id <> '' AND external_id = btrim(external_id));

UPDATE workspace_external_identity_bind_token
SET expires_at = statement_timestamp()
WHERE provider <> 'popo' AND external_id !~ '^[0-9]+$'
  AND redeemed_at IS NULL AND expires_at > statement_timestamp();

UPDATE workspace_external_identity
SET previous_external_id = external_id, external_id = NULL
WHERE provider <> 'popo' AND external_id !~ '^[0-9]+$';

ALTER TABLE workspace_service_token ALTER COLUMN scopes DROP DEFAULT;
