-- +goose Up
-- +goose StatementBegin
ALTER TABLE transactions
ADD COLUMN IF NOT EXISTS is_deleted BOOLEAN NOT NULL DEFAULT false;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE transactions
DROP COLUMN IF EXISTS is_deleted;
-- +goose StatementEnd
