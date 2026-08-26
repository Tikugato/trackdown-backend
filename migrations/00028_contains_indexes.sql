-- +goose Up
CREATE EXTENSION IF NOT EXISTS pg_trgm;
DROP INDEX song_alias_prefix_idx;
DROP INDEX artist_prefix_idx;
CREATE INDEX song_alias_trgm_idx ON song_alias USING gin (alias_normalized gin_trgm_ops);
CREATE INDEX artist_trgm_idx ON artist USING gin (name_normalized gin_trgm_ops);

-- +goose Down
DROP INDEX artist_trgm_idx;
DROP INDEX song_alias_trgm_idx;
CREATE INDEX song_alias_prefix_idx ON song_alias (alias_normalized text_pattern_ops);
CREATE INDEX artist_prefix_idx ON artist (name_normalized text_pattern_ops);
