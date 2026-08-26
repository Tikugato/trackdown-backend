-- +goose Up
ALTER TABLE game ADD COLUMN seed text NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE game DROP COLUMN seed;
