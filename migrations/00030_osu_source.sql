-- +goose Up
INSERT INTO source (id, kind, name, is_active)
VALUES ('01a032fc-dc74-728c-901a-bf045776fb03', 'osu', 'osu!', true);

-- +goose Down
DELETE FROM song_difficulty WHERE source_id IN (SELECT id FROM source WHERE kind = 'osu');
DELETE FROM song_source WHERE source_id IN (SELECT id FROM source WHERE kind = 'osu');
DELETE FROM pool_song WHERE pool_id IN (SELECT id FROM pool WHERE source_id IN (SELECT id FROM source WHERE kind = 'osu'));
DELETE FROM pool WHERE source_id IN (SELECT id FROM source WHERE kind = 'osu');
DELETE FROM source WHERE kind = 'osu';
