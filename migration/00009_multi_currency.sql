-- +goose Up
-- +goose StatementBegin
ALTER TABLE month_accounts ADD COLUMN IF NOT EXISTS currency TEXT NOT NULL DEFAULT 'NPR';

CREATE TABLE IF NOT EXISTS exchange_rates (
  currency TEXT PRIMARY KEY,
  npr_per_unit NUMERIC(18, 6) NOT NULL CHECK (npr_per_unit > 0),
  source TEXT NOT NULL,
  rate_date DATE,
  fetched_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP
);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS exchange_rates;
ALTER TABLE month_accounts DROP COLUMN IF EXISTS currency;
-- +goose StatementEnd
