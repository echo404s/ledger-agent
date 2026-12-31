-- 回滚时恢复迁移 4 完成后的历史外键结构；若存在孤儿数据，恢复会失败，需先清理。
ALTER TABLE messages
    ADD CONSTRAINT messages_conversation_id_fkey
        FOREIGN KEY (conversation_id)
        REFERENCES conversations (id) ON DELETE CASCADE;

ALTER TABLE conversation_drafts
    ADD CONSTRAINT conversation_drafts_user_id_fkey
        FOREIGN KEY (user_id)
        REFERENCES users (id) ON DELETE RESTRICT,
    ADD CONSTRAINT conversation_drafts_conversation_fk
        FOREIGN KEY (conversation_id, user_id)
        REFERENCES conversations (id, user_id) ON DELETE RESTRICT;
