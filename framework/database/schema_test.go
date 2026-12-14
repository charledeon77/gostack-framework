/*
Purpose:
This file contains unit tests for the schema Table DDL compiler in the database package.
It validates that fluent column definitions are correctly translated into database-specific SQL.

Philosophy:
Fast, independent unit tests that verify compilation logic at the string level,
without spinning up live database instances.

Architecture:
Instantiates Table structs configured with different drivers, chains fluent methods,
and asserts the exact string match of compiled DDL against expected driver dialects.

Implementation:
- TestTableCompileMySQL: Verifies compiled SQL for MySQL columns.
- TestTableCompilePostgres: Verifies compiled SQL for PostgreSQL columns.
*/
package database

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/charledeon77/gostack-framework/framework/contract"
	_ "modernc.org/sqlite"
)

func TestTableCompileMySQL(t *testing.T) {
	tbl := NewTable("mysql")
	tbl.ID()
	tbl.String("email").Unique()
	tbl.Integer("age").Nullable()
	tbl.Boolean("is_active").Default(1)
	tbl.Text("bio")
	tbl.Timestamps()

	ddl := tbl.Compile("users")

	expectedClauses := []string{
		"id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY",
		"email VARCHAR(255) NOT NULL UNIQUE",
		"age INT NULL",
		"is_active TINYINT(1) NOT NULL DEFAULT 1",
		"bio TEXT NOT NULL",
		"created_at DATETIME NOT NULL",
		"updated_at DATETIME NULL",
	}

	for _, clause := range expectedClauses {
		if !strings.Contains(ddl, clause) {
			t.Errorf("Expected compiled DDL to contain: %q\nGot:\n%s", clause, ddl)
		}
	}
}

func TestTableCompilePostgres(t *testing.T) {
	tbl := NewTable("postgres")
	tbl.ID()
	tbl.String("email").Unique()
	tbl.Integer("age").Nullable()
	tbl.Boolean("is_active").Default(true)
	tbl.Text("bio")
	tbl.Timestamps()

	ddl := tbl.Compile("users")

	expectedClauses := []string{
		"id BIGSERIAL PRIMARY KEY",
		"email VARCHAR(255) NOT NULL UNIQUE",
		"age INT NULL",
		"is_active BOOLEAN NOT NULL DEFAULT true",
		"bio TEXT NOT NULL",
		"created_at TIMESTAMPTZ NOT NULL",
		"updated_at TIMESTAMPTZ NULL",
	}

	for _, clause := range expectedClauses {
		if !strings.Contains(ddl, clause) {
			t.Errorf("Expected compiled DDL to contain: %q\nGot:\n%s", clause, ddl)
		}
	}
}

type mockSchemaTx struct {
	queries []string
	args    [][]any
}

func (m *mockSchemaTx) Exec(sql string, args ...any) error {
	m.queries = append(m.queries, sql)
	m.args = append(m.args, args)
	return nil
}

func (m *mockSchemaTx) ExecContext(ctx context.Context, sql string, args ...any) error {
	m.queries = append(m.queries, sql)
	m.args = append(m.args, args)
	return nil
}

func (m *mockSchemaTx) Query(sql string, args ...any) (any, error) { return nil, nil }
func (m *mockSchemaTx) QueryContext(ctx context.Context, sql string, args ...any) (any, error) {
	return nil, nil
}
func (m *mockSchemaTx) Commit() error   { return nil }
func (m *mockSchemaTx) Rollback() error { return nil }

func TestBuilderExecAndRaw(t *testing.T) {
	tx := &mockSchemaTx{}
	builder := NewBuilder(tx, "sqlite")

	err := builder.Exec("ALTER TABLE users ADD COLUMN age INT", 42)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	err = builder.Raw("CREATE INDEX idx_users_email ON users(email)")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(tx.queries) != 2 {
		t.Fatalf("expected 2 queries, got %d", len(tx.queries))
	}

	if tx.queries[0] != "ALTER TABLE users ADD COLUMN age INT" {
		t.Errorf("expected first query to be ALTER TABLE, got %q", tx.queries[0])
	}
	if len(tx.args[0]) != 1 || tx.args[0][0] != 42 {
		t.Errorf("expected argument 42, got %v", tx.args[0])
	}

	if tx.queries[1] != "CREATE INDEX idx_users_email ON users(email)" {
		t.Errorf("expected second query to be CREATE INDEX, got %q", tx.queries[1])
	}
}

func TestPAR07_IndexesForeignKeysDefaultsAndAlterMatrix(t *testing.T) {
	// 1. Cross-driver compilation (postgres, mysql, sqlite) + single-quote default escaping
	for _, drv := range []string{"postgres", "mysql", "sqlite"} {
		tbl := NewTable(drv)
		tbl.ID()
		tbl.Integer("user_id")
		tbl.String("note").Default("it's fine")
		tbl.Index("user_id")
		tbl.UniqueIndex("user_id", "note")
		tbl.Foreign("user_id").References("id").On("users").OnDelete("CASCADE").OnUpdate("NO ACTION")

		ddl := tbl.Compile("posts")
		if !strings.Contains(ddl, "DEFAULT 'it''s fine'") {
			t.Fatalf("[%s] expected escaped single quote in default, got:\n%s", drv, ddl)
		}
		if !strings.Contains(ddl, "FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE ON UPDATE NO ACTION") {
			t.Fatalf("[%s] expected foreign key clause, got:\n%s", drv, ddl)
		}
		idxs := tbl.CompileIndexes("posts")
		if len(idxs) != 2 {
			t.Fatalf("[%s] expected 2 index statements, got %d", drv, len(idxs))
		}
		if !strings.Contains(idxs[0], "idx_posts_user_id") || !strings.Contains(idxs[1], "UNIQUE INDEX") {
			t.Fatalf("[%s] unexpected index statements: %v", drv, idxs)
		}
	}

	// 2. Real SQLite execution: Create with Index/UniqueIndex/Foreign + DropColumn + RenameColumn + DropIndex
	adapter, err := NewSQLAdapter("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer adapter.Close()
	sqlDB := adapter.db
	tx, err := adapter.BeginTx()
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	b := NewBuilder(tx, "sqlite")
	if err := b.Create("users", func(tbl *Table) {
		tbl.ID()
		tbl.String("email").Unique()
	}); err != nil {
		t.Fatalf("create users: %v", err)
	}
	if err := b.Create("posts", func(tbl *Table) {
		tbl.ID()
		tbl.Integer("user_id")
		tbl.String("title").Default("user's post")
		tbl.String("legacy_col").Nullable()
		tbl.Index("user_id")
		tbl.UniqueIndex("user_id", "title")
		tbl.Foreign("user_id").References("id").On("users").OnDelete("CASCADE")
	}); err != nil {
		t.Fatalf("create posts: %v", err)
	}
	if err := b.RenameColumn("posts", "title", "headline"); err != nil {
		t.Fatalf("RenameColumn failed: %v", err)
	}
	if err := b.DropColumn("posts", "legacy_col"); err != nil {
		t.Fatalf("DropColumn failed: %v", err)
	}
	if err := b.DropIndex("posts", "idx_posts_user_id"); err != nil {
		t.Fatalf("DropIndex failed: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit tx: %v", err)
	}

	// Verify single-quote default survived intact on insert
	if _, err := sqlDB.Exec(`INSERT INTO users (email) VALUES ('a@b.com')`); err != nil {
		t.Fatalf("insert user: %v", err)
	}
	if _, err := sqlDB.Exec(`INSERT INTO posts (user_id) VALUES (1)`); err != nil {
		t.Fatalf("insert post with default: %v", err)
	}
	var headline string
	if err := sqlDB.QueryRow(`SELECT headline FROM posts WHERE user_id = 1`).Scan(&headline); err != nil {
		t.Fatalf("select renamed column: %v", err)
	}
	if headline != "user's post" {
		t.Fatalf("expected default %q, got %q", "user's post", headline)
	}
}

type factoryTestUser struct {
	ID    int64  `db:"id"`
	Email string `db:"email"`
	Role  string `db:"role"`
}

func TestDX02_FactorySequencesStatesAndAfterCreating(t *testing.T) {
	adapter, err := NewSQLAdapter("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer adapter.Close()
	sqlDB := adapter.db

	if _, err := sqlDB.Exec(`CREATE TABLE f_users (id INTEGER PRIMARY KEY AUTOINCREMENT, email TEXT NOT NULL, role TEXT NOT NULL)`); err != nil {
		t.Fatalf("create f_users: %v", err)
	}
	if _, err := sqlDB.Exec(`CREATE TABLE f_profiles (id INTEGER PRIMARY KEY AUTOINCREMENT, user_id INTEGER NOT NULL, bio TEXT NOT NULL)`); err != nil {
		t.Fatalf("create f_profiles: %v", err)
	}

	userFactory := NewFactory(func(seq int64) factoryTestUser {
		return factoryTestUser{
			Email: "user" + string(rune('0'+seq)) + "@example.com",
			Role:  "member",
		}
	}).WithDB(adapter, "f_users")

	adminFactory := userFactory.State(func(u *factoryTestUser, seq int64) {
		u.Role = "admin"
	}).AfterCreating(func(db contract.Database, u *factoryTestUser) error {
		return New(db, "f_profiles").Insert(map[string]any{
			"user_id": u.ID,
			"bio":     "admin profile",
		})
	})

	u1 := userFactory.Make()
	u2 := userFactory.Make()
	if u1.Email == u2.Email {
		t.Fatalf("expected unique sequence emails, got %q and %q", u1.Email, u2.Email)
	}

	created, err := adminFactory.Create()
	if err != nil {
		t.Fatalf("Factory.Create failed: %v", err)
	}
	if created.ID <= 0 || created.Role != "admin" {
		t.Fatalf("unexpected created user: %+v", created)
	}

	var bio string
	if err := sqlDB.QueryRow(`SELECT bio FROM f_profiles WHERE user_id = ?`, created.ID).Scan(&bio); err != nil {
		t.Fatalf("expected AfterCreating relation row, got err: %v", err)
	}
	if bio != "admin profile" {
		t.Fatalf("expected bio %q, got %q", "admin profile", bio)
	}
}

type noopSeeder struct{ ran bool }

func (s *noopSeeder) Run() error { s.ran = true; return nil }

func TestDX02_SeederProductionGuard(t *testing.T) {
	s := &noopSeeder{}
	RegisterSeeder("ProdGuardTestSeeder", s)
	defer delete(seederRegistry, "ProdGuardTestSeeder")

	os.Setenv("APP_ENV", "production")
	defer os.Unsetenv("APP_ENV")

	if err := RunSeeder("ProdGuardTestSeeder"); err == nil {
		t.Fatal("expected RunSeeder to refuse in APP_ENV=production")
	}
	if err := RunAllSeeders(); err == nil {
		t.Fatal("expected RunAllSeeders to refuse in APP_ENV=production")
	}
	if s.ran {
		t.Fatal("seeder should not have executed in production without force")
	}
	if err := RunSeederWithForce("ProdGuardTestSeeder", true); err != nil {
		t.Fatalf("expected RunSeederWithForce(..., true) to succeed, got: %v", err)
	}
	if !s.ran {
		t.Fatal("expected forced seeder to run")
	}
}
