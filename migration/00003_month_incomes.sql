-- +goose Up
-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS month_incomes (
  id UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
  month_id UUID REFERENCES budget_months(id) ON DELETE CASCADE,
  source TEXT NOT NULL,
  amount NUMERIC(12, 2) NOT NULL DEFAULT 0,
  UNIQUE(month_id, source)
);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS month_incomes;
-- +goose StatementEnd
