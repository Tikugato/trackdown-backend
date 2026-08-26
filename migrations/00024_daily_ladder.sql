-- +goose Up
ALTER TABLE daily_challenge DROP CONSTRAINT daily_challenge_challenge_date_key;
ALTER TABLE daily_challenge ADD CONSTRAINT daily_challenge_pool_date_key UNIQUE (pool_id, challenge_date);
CREATE INDEX daily_challenge_date_idx ON daily_challenge (challenge_date);

ALTER TABLE daily_attempt
    DROP COLUMN solved_ms,
    ADD COLUMN clip_length_ms integer NOT NULL DEFAULT 0 CHECK (clip_length_ms >= 0),
    ADD COLUMN hints text[] NOT NULL DEFAULT '{}',
    ADD COLUMN guesses text[] NOT NULL DEFAULT '{}',
    ADD COLUMN started_at timestamptz NOT NULL DEFAULT now();

-- +goose Down
ALTER TABLE daily_attempt
    DROP COLUMN started_at,
    DROP COLUMN guesses,
    DROP COLUMN hints,
    DROP COLUMN clip_length_ms,
    ADD COLUMN solved_ms integer CHECK (solved_ms >= 0);
UPDATE daily_attempt SET solved_ms = 0 WHERE solved;
ALTER TABLE daily_attempt ADD CONSTRAINT daily_attempt_check CHECK (solved = (solved_ms IS NOT NULL));

DROP INDEX daily_challenge_date_idx;
ALTER TABLE daily_challenge DROP CONSTRAINT daily_challenge_pool_date_key;
DELETE FROM daily_challenge a USING daily_challenge b WHERE a.challenge_date = b.challenge_date AND a.id > b.id;
ALTER TABLE daily_challenge ADD CONSTRAINT daily_challenge_challenge_date_key UNIQUE (challenge_date);
