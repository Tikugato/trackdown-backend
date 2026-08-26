-- +goose Up
ALTER TABLE player ADD COLUMN colour text CHECK (colour ~ '^#[0-9a-fA-F]{6}$');

-- +goose Down
ALTER TABLE player DROP COLUMN colour;
