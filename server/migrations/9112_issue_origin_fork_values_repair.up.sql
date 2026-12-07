-- Repair databases that applied the pre-adaptation 667/668 pair before the
-- fork's origin values were merged into migration 667. Those databases keep a
-- validated CHECK with upstream's values only; the fork's 9094 migration
-- cannot restore them because it was already recorded when the database was
-- upgraded. Rebuild the constraint with the full origin set and validate it.
ALTER TABLE issue DROP CONSTRAINT IF EXISTS issue_origin_type_check;
ALTER TABLE issue ADD CONSTRAINT issue_origin_type_check
    CHECK (origin_type IN ('autopilot', 'quick_create', 'lark_chat', 'slack_chat', 'agent_create', 'dingtalk_chat', 'wecom_chat', 'telegram_chat', 'popo_chat', 'requirement_chat', 'requirement_delegation', 'weixin_chat'))
    NOT VALID;
ALTER TABLE issue VALIDATE CONSTRAINT issue_origin_type_check;