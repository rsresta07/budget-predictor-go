-- +goose Up
-- +goose StatementBegin
ALTER TABLE recurring_items ADD COLUMN IF NOT EXISTS frequency TEXT NOT NULL DEFAULT 'monthly';
ALTER TABLE recurring_items ADD COLUMN IF NOT EXISTS due_day INT NOT NULL DEFAULT 1;
ALTER TABLE recurring_items ADD COLUMN IF NOT EXISTS due_month INT NOT NULL DEFAULT 0;

CREATE TABLE IF NOT EXISTS category_allowances (
  id UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
  user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  category TEXT NOT NULL,
  amount NUMERIC(12, 2) NOT NULL CHECK (amount >= 0),
  rollover BOOLEAN NOT NULL DEFAULT false,
  created_at TIMESTAMP WITH TIME ZONE DEFAULT CURRENT_TIMESTAMP,
  UNIQUE(user_id, category)
);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS category_allowances;
ALTER TABLE recurring_items DROP COLUMN IF EXISTS due_month;
ALTER TABLE recurring_items DROP COLUMN IF EXISTS due_day;
ALTER TABLE recurring_items DROP COLUMN IF EXISTS frequency;
-- +goose StatementEnd
