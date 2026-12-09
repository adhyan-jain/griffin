package tests

import (
	"context"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/griffin/core/internal/database"
	"github.com/griffin/core/migrations"
)

// newScratchDB creates an empty throwaway database next to the test DB and returns a connected
// pool. It never touches the shared test database.
func newScratchDB(t *testing.T) *database.DB {
	t.Helper()
	base := os.Getenv("GRIFFIN_TEST_DB_URL")
	if base == "" {
		base = TestDBURL
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	cfg, err := pgx.ParseConfig(base)
	if err != nil {
		t.Fatal(err)
	}
	admin, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		t.Fatalf("connect admin: %v", err)
	}
	defer admin.Close(ctx)

	name := "mig_" + strings.ReplaceAll(uuid.NewString()[:12], "-", "")
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatalf("create scratch db: %v", err)
	}
	t.Cleanup(func() {
		c2, cancel2 := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel2()
		a, err := pgx.ConnectConfig(c2, cfg)
		if err != nil {
			return
		}
		defer a.Close(c2)
		_, _ = a.Exec(c2, "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)")
	})

	scratchURL, err := url.Parse(base)
	require.NoError(t, err)
	scratchURL.Path = "/" + name
	db, err := database.Connect(ctx, scratchURL.String())
	if err != nil {
		t.Fatalf("connect scratch: %v", err)
	}
	t.Cleanup(db.Close)
	return db
}

func count(t *testing.T, db *database.DB, q string) int {
	t.Helper()
	var n int
	if err := db.Pool.QueryRow(context.Background(), q).Scan(&n); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return n
}

func TestMigrateAppliesOnceAndIsRepeatable(t *testing.T) {
	db := newScratchDB(t)
	ctx := context.Background()

	done, err := database.Migrate(ctx, db, migrations.FS, database.MigrateOptions{LocalAuthShim: true})
	if err != nil {
		t.Fatalf("first migrate: %v", err)
	}
	ups, _ := fs.Glob(migrations.FS, "*.up.sql")
	want := len(ups)
	if len(done) != want {
		t.Fatalf("want %d migrations applied, got %v", want, done)
	}
	done, err = database.Migrate(ctx, db, migrations.FS, database.MigrateOptions{LocalAuthShim: true})
	if err != nil || len(done) != 0 {
		t.Fatalf("second migrate must be a no-op: done=%v err=%v", done, err)
	}
	if n := count(t, db, "SELECT count(*) FROM schema_migrations"); n != want {
		t.Fatalf("want %d recorded versions, got %d", want, n)
	}
	if err := database.CheckSchema(ctx, db, migrations.FS); err != nil {
		t.Fatalf("CheckSchema after migrate: %v", err)
	}
}

func TestMigrateRefusesPlainPostgresWithoutShim(t *testing.T) {
	db := newScratchDB(t)
	_, err := database.Migrate(context.Background(), db, migrations.FS, database.MigrateOptions{})
	if err == nil || !strings.Contains(err.Error(), "auth.uid()") {
		t.Fatalf("expected a clear auth-schema error, got %v", err)
	}
	if n := count(t, db, "SELECT count(*) FROM pg_tables WHERE tablename='tasks'"); n != 0 {
		t.Fatal("no tables may be created when the auth schema check fails")
	}
}

// Emulates a Supabase database: auth.users and a platform-owned auth.uid() already exist.
const supabaseLikeAuth = `
CREATE SCHEMA auth;
CREATE TABLE auth.users (id uuid PRIMARY KEY, email text, aud text);
CREATE FUNCTION auth.uid() RETURNS uuid LANGUAGE sql STABLE AS $$
    SELECT coalesce(nullif(current_setting('request.jwt.claims', true), '')::jsonb ->> 'sub', '')::uuid
$$;
`

func TestMigratePreservesPlatformAuthUID(t *testing.T) {
	db := newScratchDB(t)
	ctx := context.Background()

	if _, err := db.Pool.Exec(ctx, supabaseLikeAuth); err != nil {
		t.Fatalf("setup: %v", err)
	}
	before := funcSource(t, db)

	// Without the shim (the Supabase path) and, defensively, even WITH the shim flag.
	for _, shim := range []bool{false, true} {
		if _, err := database.Migrate(ctx, db, migrations.FS, database.MigrateOptions{LocalAuthShim: shim}); err != nil {
			t.Fatalf("migrate (shim=%v) on supabase-like db: %v", shim, err)
		}
		if after := funcSource(t, db); after != before {
			t.Fatalf("auth.uid() was modified (shim=%v):\nbefore=%q\nafter=%q", shim, before, after)
		}
	}
	if !strings.Contains(before, "request.jwt.claims") {
		t.Fatal("test precondition: unexpected function body")
	}
}

func funcSource(t *testing.T, db *database.DB) string {
	t.Helper()
	var src string
	err := db.Pool.QueryRow(context.Background(),
		`SELECT p.prosrc FROM pg_proc p JOIN pg_namespace n ON n.oid=p.pronamespace WHERE n.nspname='auth' AND p.proname='uid'`).Scan(&src)
	if err != nil {
		t.Fatal(err)
	}
	return src
}

func TestMigrateDetectsTamperedMigration(t *testing.T) {
	db := newScratchDB(t)
	ctx := context.Background()
	if _, err := database.Migrate(ctx, db, migrations.FS, database.MigrateOptions{LocalAuthShim: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Pool.Exec(ctx, "UPDATE schema_migrations SET checksum='deadbeef' WHERE version LIKE '000002%'"); err != nil {
		t.Fatal(err)
	}
	if _, err := database.Migrate(ctx, db, migrations.FS, database.MigrateOptions{LocalAuthShim: true}); err == nil ||
		!strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("expected checksum mismatch, got %v", err)
	}
	if err := database.CheckSchema(ctx, db, migrations.FS); err == nil {
		t.Fatal("CheckSchema must fail on a tampered migration")
	}
}

func TestMigrateConcurrentRunnersSerialize(t *testing.T) {
	db := newScratchDB(t)
	var wg sync.WaitGroup
	errs := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := database.Migrate(context.Background(), db, migrations.FS, database.MigrateOptions{LocalAuthShim: true})
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent migrate failed: %v", err)
		}
	}
	if n := count(t, db, "SELECT count(*) FROM schema_migrations"); n != embeddedMigrationCount() {
		t.Fatalf("want %d versions, got %d", embeddedMigrationCount(), n)
	}
}

func TestCheckSchemaIsReadOnly(t *testing.T) {
	db := newScratchDB(t)
	ctx := context.Background()
	if err := database.CheckSchema(ctx, db, migrations.FS); err == nil {
		t.Fatal("CheckSchema must fail on an unmigrated database")
	}
	if n := count(t, db, "SELECT count(*) FROM pg_tables WHERE schemaname='public'"); n != 0 {
		t.Fatalf("CheckSchema created %d tables; it must be read-only", n)
	}
}

func TestRLSForcedOnAllTenantTables(t *testing.T) {
	db := newScratchDB(t)
	if _, err := database.Migrate(context.Background(), db, migrations.FS, database.MigrateOptions{LocalAuthShim: true}); err != nil {
		t.Fatal(err)
	}
	n := count(t, db, `SELECT count(*) FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace
		WHERE n.nspname='public' AND c.relkind='r' AND c.relname <> 'schema_migrations'
		AND NOT (c.relrowsecurity AND c.relforcerowsecurity)`)
	if n != 0 {
		t.Fatalf("%d public tables lack ENABLE+FORCE row level security", n)
	}
}

func TestServerNeverMigratesAtStartup(t *testing.T) {
	src, err := os.ReadFile("../cmd/griffin-server/main.go")
	if err != nil {
		t.Fatal(err)
	}
	s := string(src)
	if strings.Contains(s, "database.Migrate(") || strings.Contains(s, "RunMigrations") {
		t.Fatal("the server must not apply migrations at startup")
	}
	if !strings.Contains(s, "database.CheckSchema(") {
		t.Fatal("the server must verify the schema (read-only) at startup")
	}
}

// embeddedMigrationCount is how many migrations the binaries carry, so these tests do not go stale with each new one.
func embeddedMigrationCount() int {
	ups, _ := fs.Glob(migrations.FS, "*.up.sql")
	return len(ups)
}

func TestMigrations_000028_000029_UpDownUp(t *testing.T) {
	db := newScratchDB(t)
	ctx := context.Background()

	// Initial up to 000029
	_, err := database.Migrate(ctx, db, migrations.FS, database.MigrateOptions{LocalAuthShim: true})
	if err != nil {
		t.Fatalf("migrate up: %v", err)
	}

	// Down 000029
	down29, err := fs.ReadFile(migrations.FS, "000029_permission_memory_roadblocks_memory_docs.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Pool.Exec(ctx, string(down29)); err != nil {
		t.Fatalf("down 000029 failed: %v", err)
	}

	// Down 000028
	down28, err := fs.ReadFile(migrations.FS, "000028_task_status_awaiting_input.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Pool.Exec(ctx, string(down28)); err != nil {
		t.Fatalf("down 000028 failed: %v", err)
	}

	// Verify tables dropped
	if n := count(t, db, "SELECT count(*) FROM pg_tables WHERE tablename IN ('permission_memory','roadblocks','memory_docs')"); n != 0 {
		t.Fatalf("expected tables dropped after down, found %d", n)
	}

	// Up 000028
	up28, err := fs.ReadFile(migrations.FS, "000028_task_status_awaiting_input.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Pool.Exec(ctx, string(up28)); err != nil {
		t.Fatalf("up 000028 failed: %v", err)
	}

	// Up 000029
	up29, err := fs.ReadFile(migrations.FS, "000029_permission_memory_roadblocks_memory_docs.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Pool.Exec(ctx, string(up29)); err != nil {
		t.Fatalf("up 000029 failed: %v", err)
	}

	// Verify tables recreated with RLS
	if n := count(t, db, "SELECT count(*) FROM pg_tables WHERE tablename IN ('permission_memory','roadblocks','memory_docs')"); n != 3 {
		t.Fatalf("expected 3 tables recreated after up, found %d", n)
	}

	n := count(t, db, `SELECT count(*) FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace
		WHERE n.nspname='public' AND c.relkind='r' AND c.relname <> 'schema_migrations'
		AND NOT (c.relrowsecurity AND c.relforcerowsecurity)`)
	if n != 0 {
		t.Fatalf("%d public tables lack ENABLE+FORCE row level security after up-down-up", n)
	}
}

// Exercise the upgrade on populated v27 tables, including the event INSERT still
// issued by v27 binaries. Only generated data goes into the rehearsal database.
func TestPopulatedV27Upgrade(t *testing.T) {
	db := newScratchDB(t)
	ctx := context.Background()
	before, after := fstest.MapFS{}, fstest.MapFS{}
	files, err := fs.Glob(migrations.FS, "*.up.sql")
	require.NoError(t, err)
	for _, name := range append(files, "local/auth_shim.sql") {
		b, err := fs.ReadFile(migrations.FS, name)
		require.NoError(t, err)
		if name < "000030" || strings.HasPrefix(name, "local/") {
			after[name] = &fstest.MapFile{Data: b}
		}
		if name < "000028" || strings.HasPrefix(name, "local/") {
			before[name] = after[name]
		}
	}
	done, err := database.Migrate(ctx, db, before, database.MigrateOptions{LocalAuthShim: true})
	require.NoError(t, err)
	require.Len(t, done, 27)
	owner := CreateTestUser(t, db, "rehearsal@example.test")
	_, err = db.Pool.Exec(ctx, `INSERT INTO tasks(user_id,title,goal,status)
        SELECT $1,'synthetic '||i,'fixture',CASE WHEN i<=505 THEN 'COMPLETED'::task_status
        WHEN i<=512 THEN 'QUEUED' WHEN i<=519 THEN 'AWAITING_APPROVAL' WHEN i<=526 THEN 'FAILED' ELSE 'CANCELLED' END
        FROM generate_series(1,537) i`, owner)
	require.NoError(t, err)
	_, err = db.Pool.Exec(ctx, `INSERT INTO task_events(task_id,event_type,message) SELECT id,'LOG','fixture' FROM tasks;
        INSERT INTO task_attempts(task_id,worker_id,status) SELECT id,'fixture','RUNNING' FROM tasks WHERE status='COMPLETED' LIMIT 113`)
	require.NoError(t, err)
	_, err = db.Pool.Exec(ctx, `INSERT INTO schedules(user_id,name,cron_expression,next_run_at,is_paused)
        SELECT $1,'fixture '||i,'0 8 * * *',now(),i>3 FROM generate_series(1,15) i`, owner)
	require.NoError(t, err)
	done, err = database.Migrate(ctx, db, after, database.MigrateOptions{})
	require.NoError(t, err)
	require.Len(t, done, 2)
	require.NoError(t, database.CheckSchema(ctx, db, before))
	_, err = db.Pool.Exec(ctx, `INSERT INTO task_events(task_id,event_type,message) SELECT id,'LOG','legacy writer' FROM tasks LIMIT 1`)
	require.NoError(t, err)
	require.Equal(t, 538, count(t, db, `SELECT count(*) FROM task_events e JOIN tasks t ON t.id=e.task_id WHERE e.user_id=t.user_id AND e.seq IS NOT NULL`))
	require.Equal(t, 12, count(t, db, `SELECT count(*) FROM schedules WHERE is_paused`))
	require.Equal(t, 3, count(t, db, `SELECT count(*) FROM schedules WHERE NOT is_paused`))
	require.Equal(t, 113, count(t, db, `SELECT count(*) FROM task_attempts WHERE status='RUNNING' AND usage IS NULL`))
	t.Run("historical repair requires the exact inventory", func(t *testing.T) {
		bin, err := exec.LookPath("psql")
		if err != nil {
			t.Skip("psql required for maintenance script rehearsal")
		}
		cfg := db.Pool.Config().ConnConfig
		run := func(args ...string) (string, error) {
			cmd := exec.CommandContext(ctx, bin, append([]string{"-X", "-qAt", "--no-password"}, args...)...)
			cmd.Env = append(os.Environ(), "PGHOST="+cfg.Host, "PGPORT="+strconv.Itoa(int(cfg.Port)), "PGUSER="+cfg.User, "PGDATABASE="+cfg.Database, "PGPASSWORD="+cfg.Password)
			data, err := cmd.CombinedOutput()
			return string(data), err
		}
		report, err := run("-f", "../infra/ops/outcome-baseline.sql")
		require.NoError(t, err)
		fields := strings.Fields(report)
		fingerprint := fields[len(fields)-1]
		require.Len(t, fingerprint, 64)
		repair := func(digest string) (string, error) {
			return run("-v", "approved_fingerprint="+digest, "-f", "../infra/ops/reconcile-stale-attempts.sql")
		}
		_, err = repair(strings.Repeat("0", 64))
		require.Error(t, err)
		require.Equal(t, 113, count(t, db, "SELECT count(*) FROM task_attempts WHERE status='RUNNING'"))
		output, err := repair(fingerprint)
		require.NoError(t, err, output)
		require.Equal(t, 113, count(t, db, "SELECT count(*) FROM task_attempts WHERE status='UNKNOWN' AND usage IS NULL AND completed_at IS NULL"))
		require.Equal(t, 113, count(t, db, "SELECT count(*) FROM task_events WHERE event_type='ATTEMPT_RECONCILED' AND metadata->>'previous_status'='RUNNING'"))
		_, err = repair(fingerprint)
		require.Error(t, err)
	})

}
