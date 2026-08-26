-- +goose Up
ALTER TABLE round_hint DROP CONSTRAINT round_hint_kind_check;
ALTER TABLE round_hint ADD CONSTRAINT round_hint_kind_check
    CHECK (kind IN ('duration', 'bpm', 'ranked_date', 'pool', 'stars', 'complexity', 'mapper', 'cover'));

-- +goose Down
DELETE FROM round_hint WHERE kind = 'pool';
ALTER TABLE round_hint DROP CONSTRAINT round_hint_kind_check;
ALTER TABLE round_hint ADD CONSTRAINT round_hint_kind_check
    CHECK (kind IN ('duration', 'bpm', 'ranked_date', 'stars', 'complexity', 'mapper', 'cover'));
