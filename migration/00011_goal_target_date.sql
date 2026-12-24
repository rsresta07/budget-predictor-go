-- +goose Up
-- +goose StatementBegin
ALTER TABLE savings_plans ADD COLUMN IF NOT EXISTS target_date DATE;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE savings_plans DROP COLUMN IF EXISTS target_date;
-- +goose StatementEnd
