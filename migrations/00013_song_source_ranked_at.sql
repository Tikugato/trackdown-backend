-- +goose Up
ALTER TABLE song_source ADD COLUMN ranked_at timestamptz;
CREATE INDEX song_source_ranked_at_idx ON song_source (source_id, ranked_at) WHERE is_current;

-- +goose Down
DROP INDEX song_source_ranked_at_idx;
ALTER TABLE song_source DROP COLUMN ranked_at;
