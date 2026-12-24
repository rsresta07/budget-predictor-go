-- +goose Up
-- +goose StatementBegin
ALTER TABLE categories ADD COLUMN IF NOT EXISTS icon TEXT NOT NULL DEFAULT '';
ALTER TABLE categories ADD COLUMN IF NOT EXISTS color TEXT NOT NULL DEFAULT '';
ALTER TABLE categories ADD COLUMN IF NOT EXISTS bucket TEXT NOT NULL DEFAULT '';

ALTER TABLE transactions ADD COLUMN IF NOT EXISTS kind TEXT NOT NULL DEFAULT 'expense' CHECK (kind IN ('expense', 'income', 'transfer'));
ALTER TABLE transactions ADD COLUMN IF NOT EXISTS account TEXT NOT NULL DEFAULT '';
ALTER TABLE transactions ADD COLUMN IF NOT EXISTS to_account TEXT NOT NULL DEFAULT '';
ALTER TABLE transactions ADD COLUMN IF NOT EXISTS note TEXT NOT NULL DEFAULT '';
ALTER TABLE transactions ADD COLUMN IF NOT EXISTS bucket TEXT NOT NULL DEFAULT '';
-- linked: the amount is part of its month's totals, so removing the entry takes it out of them again.
ALTER TABLE transactions ADD COLUMN IF NOT EXISTS linked BOOLEAN NOT NULL DEFAULT false;
CREATE INDEX IF NOT EXISTS transactions_user_date_idx ON transactions (user_id, transaction_date DESC) WHERE is_deleted = false;

-- 'cashew': the month is exactly as last imported, so a newer backup may refresh it without asking.
ALTER TABLE budget_months ADD COLUMN IF NOT EXISTS source TEXT NOT NULL DEFAULT '';
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE budget_months DROP COLUMN IF EXISTS source;
DROP INDEX IF EXISTS transactions_user_date_idx;
ALTER TABLE transactions DROP COLUMN IF EXISTS linked;
ALTER TABLE transactions DROP COLUMN IF EXISTS bucket;
ALTER TABLE transactions DROP COLUMN IF EXISTS note;
ALTER TABLE transactions DROP COLUMN IF EXISTS to_account;
ALTER TABLE transactions DROP COLUMN IF EXISTS account;
ALTER TABLE transactions DROP COLUMN IF EXISTS kind;
ALTER TABLE categories DROP COLUMN IF EXISTS bucket;
ALTER TABLE categories DROP COLUMN IF EXISTS color;
ALTER TABLE categories DROP COLUMN IF EXISTS icon;
-- +goose StatementEnd
