-- +goose Up
UPDATE pool SET name = 'ScoreSaber' WHERE slug = 'scoresaber-ranked';
UPDATE pool SET name = 'BeatLeader' WHERE slug = 'beatleader-ranked';
UPDATE pool SET name = 'AccSaber' WHERE slug = 'accsaber-ranked';

-- +goose Down
UPDATE pool SET name = 'ScoreSaber Ranked' WHERE slug = 'scoresaber-ranked';
UPDATE pool SET name = 'BeatLeader Ranked' WHERE slug = 'beatleader-ranked';
UPDATE pool SET name = 'AccSaber Ranked' WHERE slug = 'accsaber-ranked';
