DROP TABLE conversation_drafts;

DROP INDEX messages_conversation_sequence_idx;

ALTER TABLE messages
    DROP CONSTRAINT messages_tool_calls_role_consistency,
    DROP CONSTRAINT messages_tool_call_id_consistency,
    DROP CONSTRAINT messages_tool_calls_array,
    DROP COLUMN sequence,
    DROP COLUMN tool_call_id,
    DROP COLUMN tool_calls;
