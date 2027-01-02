-- 为已有用户补充中性的“未指定”方式，避免收入在缺省渠道时继承消费默认方式。
INSERT INTO payment_methods (id, user_id, code, name, aliases, is_default, created_at, updated_at)
SELECT gen_random_uuid(), u.id, 'unspecified', '未指定', ARRAY[]::TEXT[], FALSE, now(), now()
FROM users u
ON CONFLICT (user_id, code) DO NOTHING;
