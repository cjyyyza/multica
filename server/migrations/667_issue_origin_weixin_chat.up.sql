-- Extend issue.origin_type for issues created by the WeChat `/issue`
-- command. origin_id stores the chat_session id, matching the existing Lark,
-- Slack, DingTalk, and WeCom channel origins.
--
-- This fork also stores its POPO and requirement origins in origin_type.
-- Upstream's migration lists only the values upstream knows, so the fork
-- carries its own values here: this migration rebuilds the CHECK and 668
-- validates it before the fork's 9094 migration runs, and on an upgraded
-- database 9094 is already recorded and does not run again. Dropping the
-- fork's values would either fail 668's validation or silently reject new
-- POPO and requirement issues.
--
-- This only widens the allowed set. Recreate the CHECK as NOT VALID so the
-- ACCESS EXCLUSIVE lock is held briefly; migration 668 performs the table scan
-- under SHARE UPDATE EXCLUSIVE without blocking normal reads and writes.
ALTER TABLE issue DROP CONSTRAINT IF EXISTS issue_origin_type_check;
ALTER TABLE issue ADD CONSTRAINT issue_origin_type_check
    CHECK (origin_type IN ('autopilot', 'quick_create', 'lark_chat', 'slack_chat', 'agent_create', 'dingtalk_chat', 'wecom_chat', 'telegram_chat', 'popo_chat', 'requirement_chat', 'requirement_delegation', 'weixin_chat'))
    NOT VALID;