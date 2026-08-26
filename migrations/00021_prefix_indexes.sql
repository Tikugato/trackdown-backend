-- +goose Up
DROP INDEX song_alias_lookup_idx;
CREATE INDEX song_alias_prefix_idx ON song_alias (alias_normalized text_pattern_ops);
CREATE INDEX artist_prefix_idx ON artist (name_normalized text_pattern_ops);

-- +goose Down
DROP INDEX artist_prefix_idx;
DROP INDEX song_alias_prefix_idx;
CREATE INDEX song_alias_lookup_idx ON song_alias (alias_normalized);
