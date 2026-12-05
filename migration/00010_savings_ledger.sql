-- +goose Up
-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS savings_ledger (
  id UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
  user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  name TEXT NOT NULL,
  month_start DATE NOT NULL,
  delta NUMERIC(12, 2) NOT NULL,
  kind TEXT NOT NULL DEFAULT 'deposit',
  created_at TIMESTAMP WITH TIME ZONE DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS savings_ledger_user_month_idx ON savings_ledger (user_id, month_start);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS savings_ledger;
-- +goose StatementEnd
