-- 会话上下文改由应用层事务校验归属和存在性，移除本次涉及表上的外键。
ALTER TABLE conversation_drafts
    DROP CONSTRAINT conversation_drafts_conversation_fk,
    DROP CONSTRAINT conversation_drafts_user_id_fkey;

ALTER TABLE messages
    DROP CONSTRAINT messages_conversation_id_fkey;
