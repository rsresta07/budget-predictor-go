-- +goose Up
-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS debts (
  id UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
  user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  name TEXT NOT NULL,
  balance NUMERIC(14, 2) NOT NULL CHECK (balance >= 0),
  apr NUMERIC(6, 2) NOT NULL DEFAULT 0 CHECK (apr >= 0),
  min_payment NUMERIC(12, 2) NOT NULL DEFAULT 0 CHECK (min_payment >= 0),
  created_at TIMESTAMP WITH TIME ZONE DEFAULT CURRENT_TIMESTAMP,
  UNIQUE(user_id, name)
);

CREATE TABLE IF NOT EXISTS debt_balances (
  debt_id UUID NOT NULL REFERENCES debts(id) ON DELETE CASCADE,
  month_start DATE NOT NULL,
  balance NUMERIC(14, 2) NOT NULL,
  PRIMARY KEY (debt_id, month_start)
);

CREATE TABLE IF NOT EXISTS spend_tags (
  id UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
  user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  tag TEXT NOT NULL,
  amount NUMERIC(12, 2) NOT NULL CHECK (amount > 0),
  category TEXT NOT NULL DEFAULT '',
  note TEXT NOT NULL DEFAULT '',
  spent_on DATE NOT NULL,
  created_at TIMESTAMP WITH TIME ZONE DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS spend_tags_user_tag_idx ON spend_tags (user_id, tag);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS spend_tags;
DROP TABLE IF EXISTS debt_balances;
DROP TABLE IF EXISTS debts;
-- +goose StatementEnd
