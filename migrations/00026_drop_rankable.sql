-- +goose Up
ALTER TABLE pool DROP COLUMN is_rankable;
ALTER TABLE game DROP COLUMN is_ranked;

-- +goose Down
ALTER TABLE game ADD COLUMN is_ranked boolean NOT NULL DEFAULT false;
ALTER TABLE pool ADD COLUMN is_rankable boolean NOT NULL DEFAULT false;
