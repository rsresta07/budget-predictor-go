-- +goose Up
-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS planned_costs (
	id UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
	user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	name TEXT NOT NULL,
	category TEXT NOT NULL,
	bucket TEXT NOT NULL,
	amount NUMERIC(14, 2) NOT NULL CHECK (amount > 0),
	-- First day of the Nepali month the cost is expected in.
	month_start DATE NOT NULL,
	-- The entry that paid it. While that entry exists the cost is done, and it never counts as usual spending.
	entry_id UUID REFERENCES transactions(id) ON DELETE SET NULL,
	created_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp()
);
CREATE INDEX IF NOT EXISTS planned_costs_user_idx ON planned_costs (user_id, month_start);
-- +goose StatementEnd

-- +goose Down
DROP TABLE IF EXISTS planned_costs;
