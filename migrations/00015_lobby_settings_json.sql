-- +goose Up
ALTER TABLE lobby ADD COLUMN settings jsonb NOT NULL DEFAULT '{}'::jsonb;

UPDATE lobby SET settings = jsonb_build_object(
    'mode', mode,
    'guess_time_ms', guess_time_ms,
    'clip_length_ms', clip_length_ms,
    'points_to_win', points_to_win,
    'max_rounds', max_rounds,
    'hints_enabled', hints_enabled
);

ALTER TABLE lobby
    DROP COLUMN mode,
    DROP COLUMN guess_time_ms,
    DROP COLUMN clip_length_ms,
    DROP COLUMN points_to_win,
    DROP COLUMN max_rounds,
    DROP COLUMN multi_select_enabled,
    DROP COLUMN hints_enabled;

-- +goose Down
ALTER TABLE lobby
    ADD COLUMN mode text NOT NULL DEFAULT 'race' CHECK (mode IN ('bolt', 'race')),
    ADD COLUMN guess_time_ms integer NOT NULL DEFAULT 30000 CHECK (guess_time_ms > 0),
    ADD COLUMN clip_length_ms integer NOT NULL DEFAULT 5000 CHECK (clip_length_ms > 0),
    ADD COLUMN points_to_win integer NOT NULL DEFAULT 10 CHECK (points_to_win > 0),
    ADD COLUMN max_rounds integer NOT NULL DEFAULT 10 CHECK (max_rounds > 0),
    ADD COLUMN multi_select_enabled boolean NOT NULL DEFAULT false,
    ADD COLUMN hints_enabled boolean NOT NULL DEFAULT true;

UPDATE lobby SET
    mode = coalesce(settings->>'mode', 'race'),
    guess_time_ms = coalesce((settings->>'guess_time_ms')::integer, 30000),
    clip_length_ms = coalesce((settings->>'clip_length_ms')::integer, 5000),
    points_to_win = coalesce((settings->>'points_to_win')::integer, 10),
    max_rounds = coalesce((settings->>'max_rounds')::integer, 10),
    hints_enabled = coalesce((settings->>'hints_enabled')::boolean, true);

ALTER TABLE lobby DROP COLUMN settings;
