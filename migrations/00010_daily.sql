-- +goose Up
CREATE TABLE daily_challenge (
    id uuid PRIMARY KEY,
    challenge_date date NOT NULL UNIQUE,
    pool_id uuid NOT NULL REFERENCES pool (id),
    song_id uuid NOT NULL REFERENCES song (id),
    clip_offset_ms integer NOT NULL CHECK (clip_offset_ms >= 0),
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE daily_attempt (
    daily_challenge_id uuid NOT NULL REFERENCES daily_challenge (id) ON DELETE CASCADE,
    player_id uuid NOT NULL REFERENCES player (id),
    attempts_used smallint NOT NULL DEFAULT 0 CHECK (attempts_used >= 0),
    solved boolean NOT NULL DEFAULT false,
    solved_ms integer CHECK (solved_ms >= 0),
    guess_pattern text NOT NULL DEFAULT '',
    completed_at timestamptz,
    PRIMARY KEY (daily_challenge_id, player_id),
    CHECK (solved = (solved_ms IS NOT NULL))
);

CREATE INDEX daily_attempt_player_idx ON daily_attempt (player_id);

-- +goose Down
DROP TABLE daily_attempt;
DROP TABLE daily_challenge;
