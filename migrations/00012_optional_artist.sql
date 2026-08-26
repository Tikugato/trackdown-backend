-- +goose Up
ALTER TABLE song ALTER COLUMN artist_id DROP NOT NULL;

-- +goose Down
DELETE FROM song WHERE artist_id IS NULL;
ALTER TABLE song ALTER COLUMN artist_id SET NOT NULL;
