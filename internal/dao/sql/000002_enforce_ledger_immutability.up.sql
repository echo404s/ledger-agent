-- Posted ledger entries are append-only. Corrections must be represented by a
-- new reversal action, never by mutating or removing an existing entry.
CREATE FUNCTION reject_ledger_entry_mutation() RETURNS TRIGGER
LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'ledger_entries is append-only'
        USING ERRCODE = '55000';
END;
$$;

CREATE TRIGGER ledger_entries_no_update_or_delete
    BEFORE UPDATE OR DELETE ON ledger_entries
    FOR EACH ROW
    EXECUTE FUNCTION reject_ledger_entry_mutation();

CREATE TRIGGER ledger_entries_no_truncate
    BEFORE TRUNCATE ON ledger_entries
    FOR EACH STATEMENT
    EXECUTE FUNCTION reject_ledger_entry_mutation();
