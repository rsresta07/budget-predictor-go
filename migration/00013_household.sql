-- +goose Up
-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS household_members (
  owner_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  member_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
  PRIMARY KEY (owner_id, member_id),
  CHECK (owner_id <> member_id)
);
CREATE TABLE IF NOT EXISTS entry_log (
  id UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
  owner_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  actor_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  month_id UUID NOT NULL REFERENCES budget_months(id) ON DELETE CASCADE,
  category TEXT NOT NULL,
  bucket TEXT NOT NULL,
  delta NUMERIC(14,2) NOT NULL,
  created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS entry_log_owner_month_idx ON entry_log (owner_id, month_id);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS entry_log;
DROP TABLE IF EXISTS household_members;
-- +goose StatementEnd
