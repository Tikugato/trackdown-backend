-- +goose Up
ALTER TABLE game ADD COLUMN smallest_pool integer NOT NULL DEFAULT 0 CHECK (smallest_pool >= 0);
UPDATE game g SET smallest_pool = coalesce((
    SELECT min(p.song_count) FROM pool p
    WHERE p.id::text IN (SELECT jsonb_array_elements_text(g.settings -> 'pools'))
), 0);

-- +goose Down
ALTER TABLE game DROP COLUMN smallest_pool;
