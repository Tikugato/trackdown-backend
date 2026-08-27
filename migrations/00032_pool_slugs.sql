-- +goose Up
UPDATE pool SET slug = 'scoresaber' WHERE slug = 'scoresaber-ranked';
UPDATE pool SET slug = 'beatleader' WHERE slug = 'beatleader-ranked';
UPDATE pool SET slug = 'accsaber' WHERE slug = 'accsaber-ranked';

-- +goose Down
UPDATE pool SET slug = 'scoresaber-ranked' WHERE slug = 'scoresaber';
UPDATE pool SET slug = 'beatleader-ranked' WHERE slug = 'beatleader';
UPDATE pool SET slug = 'accsaber-ranked' WHERE slug = 'accsaber';
