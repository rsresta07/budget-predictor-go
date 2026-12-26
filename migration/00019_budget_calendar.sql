-- +goose Up
-- +goose StatementBegin
-- The months this person's budget runs by. Everyone they share it with sees the same ones.
ALTER TABLE users ADD COLUMN IF NOT EXISTS budget_calendar TEXT NOT NULL DEFAULT 'nepali' CHECK (budget_calendar IN ('nepali', 'english'));
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE users DROP COLUMN IF EXISTS budget_calendar;
-- +goose StatementEnd
