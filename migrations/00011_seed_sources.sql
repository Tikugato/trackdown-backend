-- +goose Up
INSERT INTO source (id, kind, name, is_active)
VALUES ('01a032fc-dc74-728c-901a-bf045776fa2a', 'scoresaber', 'ScoreSaber', true);

-- +goose Down
DELETE FROM source WHERE kind = 'scoresaber';
