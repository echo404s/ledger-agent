-- 为模型上下文补齐 Assistant 工具调用、Tool 结果关联和稳定顺序。
ALTER TABLE messages
    ADD COLUMN tool_calls JSONB NOT NULL DEFAULT '[]'::JSONB,
    ADD COLUMN tool_call_id TEXT NOT NULL DEFAULT '',
    ADD COLUMN sequence BIGSERIAL;

ALTER TABLE messages
    ADD CONSTRAINT messages_tool_calls_array
        CHECK (jsonb_typeof(tool_calls) = 'array'),
    ADD CONSTRAINT messages_tool_call_id_consistency
        CHECK (
            (role = 'tool' AND btrim(tool_call_id) <> '')
            OR (role <> 'tool' AND tool_call_id = '')
        ),
    ADD CONSTRAINT messages_tool_calls_role_consistency
        CHECK (role = 'assistant' OR tool_calls = '[]'::JSONB);

CREATE INDEX messages_conversation_sequence_idx
    ON messages (conversation_id, sequence);

-- 未完成澄清草稿与可确认动作分离，避免缺字段内容进入 pending_actions。
CREATE TABLE conversation_drafts (
    id UUID PRIMARY KEY,
    user_id UUID NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
    conversation_id UUID NOT NULL,
    kind TEXT NOT NULL,
    payload JSONB NOT NULL,
    missing_fields TEXT[] NOT NULL DEFAULT '{}'::TEXT[],
    status TEXT NOT NULL DEFAULT 'collecting',
    expires_at TIMESTAMPTZ NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT conversation_drafts_id_user_unique UNIQUE (id, user_id),
    CONSTRAINT conversation_drafts_conversation_fk
        FOREIGN KEY (conversation_id, user_id)
        REFERENCES conversations (id, user_id) ON DELETE RESTRICT,
    CONSTRAINT conversation_drafts_kind_valid
        CHECK (kind IN ('transaction')),
    CONSTRAINT conversation_drafts_status_valid
        CHECK (status IN ('collecting', 'completed', 'cancelled', 'superseded', 'expired')),
    CONSTRAINT conversation_drafts_payload_object
        CHECK (jsonb_typeof(payload) = 'object'),
    CONSTRAINT conversation_drafts_expiry_after_creation
        CHECK (expires_at > created_at)
);

-- 同一会话最多存在一个仍在收集信息的草稿。
CREATE UNIQUE INDEX conversation_drafts_one_collecting_per_conversation_idx
    ON conversation_drafts (conversation_id)
    WHERE status = 'collecting';

CREATE INDEX conversation_drafts_user_status_idx
    ON conversation_drafts (user_id, status, updated_at DESC);
