-- 仅删除尚未被账本引用的“未指定”方式；已有收入使用该方式时保留数据，避免破坏流水外键。
DELETE FROM payment_methods pm
WHERE pm.code = 'unspecified'
  AND NOT EXISTS (
      SELECT 1 FROM ledger_entries le WHERE le.payment_method_id = pm.id
  );
