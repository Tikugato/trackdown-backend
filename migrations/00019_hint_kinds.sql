-- +goose Up
ALTER TABLE round_hint DROP CONSTRAINT round_hint_kind_check;
ALTER TABLE round_hint ADD CONSTRAINT round_hint_kind_check
    CHECK (kind IN ('duration', 'bpm', 'ranked_date', 'stars', 'mapper', 'cover'));

-- +goose Down
DELETE FROM round_hint WHERE kind = 'cover';
ALTER TABLE round_hint DROP CONSTRAINT round_hint_kind_check;
ALTER TABLE round_hint ADD CONSTRAINT round_hint_kind_check
    CHECK (kind IN ('bpm', 'stars', 'ranked_date', 'mapper', 'plays', 'duration'));
