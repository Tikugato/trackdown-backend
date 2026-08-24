-- +goose Up
CREATE TABLE player_stat (
    player_id uuid PRIMARY KEY,
    is_guest boolean NOT NULL DEFAULT false CHECK (NOT is_guest),
    games_played integer NOT NULL DEFAULT 0,
    rounds_played integer NOT NULL DEFAULT 0,
    rounds_solved integer NOT NULL DEFAULT 0,
    messages_sent integer NOT NULL DEFAULT 0,
    guesses_made integer NOT NULL DEFAULT 0,
    guesses_correct integer NOT NULL DEFAULT 0,
    guesses_near_miss integer NOT NULL DEFAULT 0,
    characters_typed integer NOT NULL DEFAULT 0,
    total_points integer NOT NULL DEFAULT 0,
    fastest_solve_ms integer CHECK (fastest_solve_ms >= 0),
    hints_triggered integer NOT NULL DEFAULT 0,
    skips_voted integer NOT NULL DEFAULT 0,
    first_blood_count integer NOT NULL DEFAULT 0,
    current_streak integer NOT NULL DEFAULT 0,
    best_streak integer NOT NULL DEFAULT 0,
    last_played_at timestamptz,
    FOREIGN KEY (player_id, is_guest) REFERENCES player (id, is_guest) ON UPDATE CASCADE ON DELETE CASCADE
);

CREATE TABLE player_pool_stat (
    player_id uuid NOT NULL,
    pool_id uuid NOT NULL REFERENCES pool (id) ON DELETE CASCADE,
    is_guest boolean NOT NULL DEFAULT false CHECK (NOT is_guest),
    ranked_rounds integer NOT NULL DEFAULT 0,
    ranked_solved integer NOT NULL DEFAULT 0,
    mean_normalized_speed numeric NOT NULL DEFAULT 0,
    rating numeric NOT NULL DEFAULT 0,
    last_played_at timestamptz,
    PRIMARY KEY (player_id, pool_id),
    FOREIGN KEY (player_id, is_guest) REFERENCES player (id, is_guest) ON UPDATE CASCADE ON DELETE CASCADE
);

CREATE INDEX player_pool_stat_leaderboard_idx ON player_pool_stat (pool_id, rating DESC);

-- +goose Down
DROP TABLE player_pool_stat;
DROP TABLE player_stat;
