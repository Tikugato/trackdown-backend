-- +goose Up
ALTER TABLE source ADD COLUMN rating_kind text NOT NULL DEFAULT 'stars' CHECK (rating_kind IN ('stars', 'complexity'));
UPDATE source SET rating_kind = 'complexity' WHERE kind = 'accsaber';

CREATE TABLE song_difficulty (
    song_id uuid NOT NULL REFERENCES song (id) ON DELETE CASCADE,
    source_id uuid NOT NULL REFERENCES source (id),
    difficulty smallint NOT NULL,
    name text NOT NULL,
    category text NOT NULL DEFAULT '',
    rating numeric(8, 2) NOT NULL DEFAULT 0,
    ranked_at timestamptz,
    refreshed_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (song_id, source_id, difficulty, category)
);

CREATE INDEX song_difficulty_rating_idx ON song_difficulty (source_id, rating);

-- +goose Down
DROP TABLE song_difficulty;
ALTER TABLE source DROP COLUMN rating_kind;
