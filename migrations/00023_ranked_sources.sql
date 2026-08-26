-- +goose Up
INSERT INTO source (id, kind, name, is_active)
VALUES ('01a032fc-dc74-728c-901a-bf045776fb01', 'beatleader', 'BeatLeader', true),
       ('01a032fc-dc74-728c-901a-bf045776fb02', 'accsaber', 'AccSaber', true);

ALTER TABLE round_hint DROP CONSTRAINT round_hint_kind_check;
ALTER TABLE round_hint ADD CONSTRAINT round_hint_kind_check
    CHECK (kind IN ('duration', 'bpm', 'ranked_date', 'stars', 'complexity', 'mapper', 'cover'));

-- +goose Down
DELETE FROM round_hint WHERE kind = 'complexity';
ALTER TABLE round_hint DROP CONSTRAINT round_hint_kind_check;
ALTER TABLE round_hint ADD CONSTRAINT round_hint_kind_check
    CHECK (kind IN ('duration', 'bpm', 'ranked_date', 'stars', 'mapper', 'cover'));

DELETE FROM song_source WHERE source_id IN (SELECT id FROM source WHERE kind IN ('beatleader', 'accsaber'));
DELETE FROM pool_song WHERE pool_id IN (SELECT id FROM pool WHERE source_id IN (SELECT id FROM source WHERE kind IN ('beatleader', 'accsaber')));
DELETE FROM pool WHERE source_id IN (SELECT id FROM source WHERE kind IN ('beatleader', 'accsaber'));
DELETE FROM source WHERE kind IN ('beatleader', 'accsaber');
