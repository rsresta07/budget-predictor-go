-- +goose Up
-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS budget_months (
  id UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
  user_id UUID REFERENCES users(id) ON DELETE CASCADE,
  name TEXT NOT NULL,
  start_date DATE NOT NULL,
  end_date DATE NOT NULL,
  starting_balance NUMERIC(12, 2) NOT NULL DEFAULT 0,
  total_net_income NUMERIC(12, 2) NOT NULL DEFAULT 0,
  budget NUMERIC(12, 2) NOT NULL DEFAULT 0,
  goal_fundamentals_pct NUMERIC(5, 2) NOT NULL DEFAULT 40,
  goal_fun_pct NUMERIC(5, 2) NOT NULL DEFAULT 40,
  goal_future_pct NUMERIC(5, 2) NOT NULL DEFAULT 20,
  created_at TIMESTAMP WITH TIME ZONE DEFAULT CURRENT_TIMESTAMP,
  UNIQUE(user_id, name)
);

CREATE TABLE IF NOT EXISTS month_expenses (
  id UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
  month_id UUID REFERENCES budget_months(id) ON DELETE CASCADE,
  category TEXT NOT NULL,
  bucket TEXT NOT NULL,
  amount NUMERIC(12, 2) NOT NULL DEFAULT 0,
  UNIQUE(month_id, category, bucket)
);

CREATE TABLE IF NOT EXISTS month_accounts (
  id UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
  month_id UUID REFERENCES budget_months(id) ON DELETE CASCADE,
  account TEXT NOT NULL,
  amount NUMERIC(12, 2) NOT NULL DEFAULT 0,
  UNIQUE(month_id, account)
);

CREATE TABLE IF NOT EXISTS savings_plans (
  id UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
  user_id UUID REFERENCES users(id) ON DELETE CASCADE,
  name TEXT NOT NULL,
  target_amount NUMERIC(12, 2) NOT NULL DEFAULT 0,
  collected_total NUMERIC(12, 2) NOT NULL DEFAULT 0,
  type TEXT NOT NULL DEFAULT 'Need',
  remarks TEXT NOT NULL DEFAULT '',
  UNIQUE(user_id, name)
);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS savings_plans;
DROP TABLE IF EXISTS month_accounts;
DROP TABLE IF EXISTS month_expenses;
DROP TABLE IF EXISTS budget_months;
-- +goose StatementEnd
