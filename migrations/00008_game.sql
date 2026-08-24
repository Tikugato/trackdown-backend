-- +goose Up
CREATE TABLE game (
    id uuid PRIMARY KEY,
    lobby_id uuid NOT NULL REFERENCES lobby (id),
    config_hash text NOT NULL,
    is_ranked boolean NOT NULL DEFAULT false,
    round_count integer NOT NULL DEFAULT 0 CHECK (round_count >= 0),
    player_count integer NOT NULL DEFAULT 0 CHECK (player_count >= 0),
    started_at timestamptz NOT NULL DEFAULT now(),
    ended_at timestamptz
);

CREATE INDEX game_lobby_idx ON game (lobby_id);

CREATE TABLE game_player (
    game_id uuid NOT NULL REFERENCES game (id),
    player_id uuid NOT NULL REFERENCES player (id),
    final_score integer NOT NULL DEFAULT 0,
    placement integer CHECK (placement > 0),
    completed boolean NOT NULL DEFAULT false,
    PRIMARY KEY (game_id, player_id)
);

CREATE INDEX game_player_player_idx ON game_player (player_id);

CREATE TABLE round (
    id uuid PRIMARY KEY,
    game_id uuid NOT NULL REFERENCES game (id),
    song_id uuid NOT NULL REFERENCES song (id),
    pool_id uuid NOT NULL REFERENCES pool (id),
    ordinal integer NOT NULL CHECK (ordinal > 0),
    clip_offset_ms integer NOT NULL CHECK (clip_offset_ms >= 0),
    clip_length_ms integer NOT NULL CHECK (clip_length_ms > 0),
    outcome text CHECK (outcome IN ('solved', 'timeout', 'skipped', 'aborted')),
    prepared_at timestamptz NOT NULL DEFAULT now(),
    started_at timestamptz,
    ended_at timestamptz,
    UNIQUE (game_id, ordinal),
    CHECK ((ended_at IS NULL) = (outcome IS NULL))
);

CREATE INDEX round_song_idx ON round (song_id);

CREATE TABLE round_result (
    round_id uuid NOT NULL REFERENCES round (id),
    player_id uuid NOT NULL REFERENCES player (id),
    correct boolean NOT NULL,
    solved_ms integer CHECK (solved_ms >= 0),
    wrong_guesses smallint NOT NULL DEFAULT 0 CHECK (wrong_guesses >= 0),
    near_misses smallint NOT NULL DEFAULT 0 CHECK (near_misses >= 0),
    points integer NOT NULL DEFAULT 0,
    placement smallint CHECK (placement > 0),
    PRIMARY KEY (round_id, player_id),
    CHECK (correct = (solved_ms IS NOT NULL)),
    CHECK (correct OR placement IS NULL)
);

CREATE INDEX round_result_player_idx ON round_result (player_id);

CREATE TABLE round_hint (
    id uuid PRIMARY KEY,
    round_id uuid NOT NULL REFERENCES round (id),
    kind text NOT NULL CHECK (kind IN ('bpm', 'stars', 'ranked_date', 'mapper', 'plays', 'duration')),
    triggered_by_player_id uuid NOT NULL REFERENCES player (id),
    revealed_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (round_id, kind)
);

CREATE TABLE round_skip_vote (
    round_id uuid NOT NULL REFERENCES round (id),
    player_id uuid NOT NULL REFERENCES player (id),
    voted_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (round_id, player_id)
);

-- +goose Down
DROP TABLE round_skip_vote;
DROP TABLE round_hint;
DROP TABLE round_result;
DROP TABLE round;
DROP TABLE game_player;
DROP TABLE game;
