-- Core schema for the single-user personal ledger.
-- Money is stored as signed integer minor units (fen); floating point is never used.

CREATE TABLE users (
    id UUID PRIMARY KEY,
    username TEXT NOT NULL,
    password_hash TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT users_username_unique UNIQUE (username),
    CONSTRAINT users_username_not_blank CHECK (btrim(username) <> ''),
    CONSTRAINT users_password_hash_not_blank CHECK (btrim(password_hash) <> '')
);

CREATE TABLE payment_methods (
    id UUID PRIMARY KEY,
    user_id UUID NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
    code TEXT NOT NULL,
    name TEXT NOT NULL,
    aliases TEXT[] NOT NULL DEFAULT '{}'::TEXT[],
    is_default BOOLEAN NOT NULL DEFAULT FALSE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT payment_methods_user_id_unique UNIQUE (id, user_id),
    CONSTRAINT payment_methods_user_code_unique UNIQUE (user_id, code),
    CONSTRAINT payment_methods_code_not_blank CHECK (btrim(code) <> ''),
    CONSTRAINT payment_methods_name_not_blank CHECK (btrim(name) <> '')
);

-- At most one default payment method per user.
CREATE UNIQUE INDEX payment_methods_one_default_per_user_idx
    ON payment_methods (user_id)
    WHERE is_default;

CREATE TABLE categories (
    id UUID PRIMARY KEY,
    user_id UUID NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
    code TEXT NOT NULL,
    name TEXT NOT NULL,
    kind TEXT NOT NULL,
    sort_order INTEGER NOT NULL DEFAULT 0,
    is_active BOOLEAN NOT NULL DEFAULT TRUE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT categories_user_id_unique UNIQUE (id, user_id),
    CONSTRAINT categories_user_kind_code_unique UNIQUE (user_id, kind, code),
    CONSTRAINT categories_kind_valid CHECK (kind IN ('expense', 'income')),
    CONSTRAINT categories_code_not_blank CHECK (btrim(code) <> ''),
    CONSTRAINT categories_name_not_blank CHECK (btrim(name) <> '')
);

CREATE TABLE conversations (
    id UUID PRIMARY KEY,
    user_id UUID NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
    title TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT conversations_id_user_unique UNIQUE (id, user_id)
);

CREATE INDEX conversations_user_updated_at_idx
    ON conversations (user_id, updated_at DESC);

CREATE TABLE messages (
    id UUID PRIMARY KEY,
    conversation_id UUID NOT NULL REFERENCES conversations (id) ON DELETE CASCADE,
    client_message_id UUID,
    role TEXT NOT NULL,
    content TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT messages_role_valid CHECK (role IN ('user', 'assistant', 'tool')),
    CONSTRAINT messages_conversation_client_id_unique UNIQUE (conversation_id, client_message_id)
);

CREATE INDEX messages_conversation_created_at_idx
    ON messages (conversation_id, created_at, id);

CREATE TABLE pending_actions (
    id UUID PRIMARY KEY,
    user_id UUID NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
    conversation_id UUID NOT NULL,
    kind TEXT NOT NULL,
    payload JSONB NOT NULL,
    status TEXT NOT NULL DEFAULT 'pending',
    expires_at TIMESTAMPTZ NOT NULL,
    decided_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT pending_actions_id_user_unique UNIQUE (id, user_id),
    CONSTRAINT pending_actions_conversation_fk
        FOREIGN KEY (conversation_id, user_id)
        REFERENCES conversations (id, user_id) ON DELETE RESTRICT,
    CONSTRAINT pending_actions_kind_valid
        CHECK (kind IN ('create_entry', 'correct_entry', 'set_budget')),
    CONSTRAINT pending_actions_status_valid
        CHECK (status IN ('pending', 'confirmed', 'cancelled', 'superseded', 'expired')),
    CONSTRAINT pending_actions_payload_is_object
        CHECK (jsonb_typeof(payload) = 'object')
);

-- A conversation has at most one live proposal. Superseded history is retained.
CREATE UNIQUE INDEX pending_actions_one_pending_per_conversation_idx
    ON pending_actions (conversation_id)
    WHERE status = 'pending';

CREATE INDEX pending_actions_user_status_idx
    ON pending_actions (user_id, status, created_at DESC);

-- Ledger entries are append-only. Corrections insert reversal and replacement
-- entries rather than updating or deleting posted history.
CREATE TABLE ledger_entries (
    id UUID PRIMARY KEY,
    user_id UUID NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
    action_id UUID NOT NULL,
    entry_no SMALLINT NOT NULL,
    entry_type TEXT NOT NULL,
    amount_minor BIGINT NOT NULL,
    currency CHAR(3) NOT NULL DEFAULT 'CNY',
    category_id UUID NOT NULL,
    payment_method_id UUID NOT NULL,
    occurred_at TIMESTAMPTZ NOT NULL,
    note TEXT NOT NULL DEFAULT '',
    reverses_entry_id UUID,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT ledger_entries_id_user_unique UNIQUE (id, user_id),
    CONSTRAINT ledger_entries_action_entry_unique UNIQUE (action_id, entry_no),
    -- PostgreSQL permits multiple NULLs in a UNIQUE constraint, so posted
    -- entries can coexist while each original entry can be reversed only once.
    CONSTRAINT ledger_entries_one_reversal_per_entry_unique UNIQUE (reverses_entry_id),
    CONSTRAINT ledger_entries_action_fk
        FOREIGN KEY (action_id, user_id)
        REFERENCES pending_actions (id, user_id) ON DELETE RESTRICT,
    CONSTRAINT ledger_entries_category_fk
        FOREIGN KEY (category_id, user_id)
        REFERENCES categories (id, user_id) ON DELETE RESTRICT,
    CONSTRAINT ledger_entries_payment_method_fk
        FOREIGN KEY (payment_method_id, user_id)
        REFERENCES payment_methods (id, user_id) ON DELETE RESTRICT,
    CONSTRAINT ledger_entries_reversal_fk
        FOREIGN KEY (reverses_entry_id, user_id)
        REFERENCES ledger_entries (id, user_id) ON DELETE RESTRICT,
    CONSTRAINT ledger_entries_entry_no_positive CHECK (entry_no > 0),
    CONSTRAINT ledger_entries_currency_format CHECK (currency ~ '^[A-Z]{3}$'),
    CONSTRAINT ledger_entries_note_length CHECK (char_length(note) <= 500),
    CONSTRAINT ledger_entries_type_and_sign CHECK (
        (entry_type = 'expense' AND amount_minor < 0 AND reverses_entry_id IS NULL)
        OR (entry_type = 'income' AND amount_minor > 0 AND reverses_entry_id IS NULL)
        OR (entry_type = 'reversal' AND amount_minor <> 0 AND reverses_entry_id IS NOT NULL)
    )
);

CREATE INDEX ledger_entries_user_occurred_at_idx
    ON ledger_entries (user_id, occurred_at DESC, id);

CREATE INDEX ledger_entries_user_category_occurred_at_idx
    ON ledger_entries (user_id, category_id, occurred_at DESC);

CREATE INDEX ledger_entries_user_payment_method_occurred_at_idx
    ON ledger_entries (user_id, payment_method_id, occurred_at DESC);
