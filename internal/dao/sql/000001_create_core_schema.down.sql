-- Reverse dependency order for 000001_create_core_schema.
DROP TABLE ledger_entries;
DROP TABLE pending_actions;
DROP TABLE messages;
DROP TABLE conversations;
DROP TABLE categories;
DROP TABLE payment_methods;
DROP TABLE users;
