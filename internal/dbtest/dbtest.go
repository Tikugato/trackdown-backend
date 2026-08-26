package dbtest

import (
	"context"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tikugato/trackdown-backend/internal/db"
)

const keep = "'goose_db_version', 'source'"

func Pool(t *testing.T, name string) *pgxpool.Pool {
	t.Helper()
	base := os.Getenv("TEST_DATABASE_URL")
	if base == "" {
		if os.Getenv("CI") != "" {
			t.Fatal("TEST_DATABASE_URL must be set in CI, these tests are not optional there")
		}
		t.Skip("set TEST_DATABASE_URL to a throwaway database to run database tests")
	}
	target := ensureDatabase(t, base, name)

	ctx := context.Background()
	pool, err := db.Open(ctx, target)
	if err != nil {
		t.Fatalf("open %s: %v", name, err)
	}
	t.Cleanup(pool.Close)

	if _, err := db.Migrate(ctx, pool); err != nil {
		t.Fatalf("migrate %s: %v", name, err)
	}
	Truncate(t, pool)
	return pool
}

func ensureDatabase(t *testing.T, base, name string) string {
	t.Helper()
	parsed, err := url.Parse(base)
	if err != nil {
		t.Fatalf("TEST_DATABASE_URL is not a URL: %v", err)
	}
	wanted := strings.TrimPrefix(parsed.Path, "/") + "_" + name

	admin, err := db.Open(context.Background(), base)
	if err != nil {
		t.Fatalf("open admin connection: %v", err)
	}
	defer admin.Close()

	_, err = admin.Exec(context.Background(), "CREATE DATABASE "+quoteIdentifier(wanted))
	if err != nil && !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("create %s: %v", wanted, err)
	}
	parsed.Path = "/" + wanted
	return parsed.String()
}

func quoteIdentifier(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

func Truncate(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	_, err := pool.Exec(context.Background(), `
		DO $$
		DECLARE tables text;
		BEGIN
			SELECT string_agg(format('%I', tablename), ', ') INTO tables
			FROM pg_tables WHERE schemaname = 'public' AND tablename NOT IN (`+keep+`);
			IF tables IS NOT NULL THEN
				EXECUTE 'TRUNCATE ' || tables || ' RESTART IDENTITY CASCADE';
			END IF;
		END $$;`)
	if err != nil {
		t.Fatalf("reset database: %v", err)
	}
}
