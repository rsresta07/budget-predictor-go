-- +goose Up
-- +goose StatementBegin
-- Money lent and borrowed are entries of their own, neither spending nor income.
ALTER TABLE transactions DROP CONSTRAINT IF EXISTS transactions_kind_check;
ALTER TABLE transactions ADD CONSTRAINT transactions_kind_check CHECK (kind IN ('expense', 'income', 'transfer', 'lent', 'borrowed'));
-- The goal an entry was paid from, or that an income went to.
ALTER TABLE transactions ADD COLUMN IF NOT EXISTS goal TEXT NOT NULL DEFAULT '';
-- What left the month's cash as loans; below 0 more was borrowed or given back than lent.
ALTER TABLE budget_months ADD COLUMN IF NOT EXISTS lent NUMERIC(12, 2) NOT NULL DEFAULT 0;
-- Which accounts hold a goal's money (NPR). It is on top of month_accounts.amount, never part of it.
CREATE TABLE IF NOT EXISTS goal_places (
  user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  goal TEXT NOT NULL,
  account TEXT NOT NULL,
  amount NUMERIC(12, 2) NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS goal_places_idx ON goal_places (user_id, LOWER(goal), LOWER(account));
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS goal_places;
ALTER TABLE budget_months DROP COLUMN IF EXISTS lent;
ALTER TABLE transactions DROP COLUMN IF EXISTS goal;
DELETE FROM transactions WHERE kind IN ('lent', 'borrowed');
ALTER TABLE transactions DROP CONSTRAINT IF EXISTS transactions_kind_check;
ALTER TABLE transactions ADD CONSTRAINT transactions_kind_check CHECK (kind IN ('expense', 'income', 'transfer'));
-- +goose StatementEnd
