/*
Grapher — GoStack Schema Definition & DDL Compiler Subsystem.

Naming Metaphor: Why Grapher?
The GoStack Schema Definition Subsystem was named Grapher because a "grapher" (or cartographer)
charts and plots complex landscapes and structural blueprints. Grapher plots out tables, columns,
constraints, keys, and indexes as a declarative map, translating clean programmatic diagrams into
robust database tables across SQL dialects.

Purpose:
This file implements the Grapher Schema Builder and Table DDL compiler for the GoStack framework.
It provides a fluent, driver-aware API for defining and compiling CREATE TABLE and DROP TABLE statements.

Philosophy:
Developers should never write raw DDL SQL. All schema definitions are expressed through
type-safe Go method calls, allowing the framework to emit the correct SQL for each driver.

Architecture:
Part of the database package. The Builder wraps a contract.Tx and dispatches DDL
operations. The Table and Column types implement the fluent DSL for schema definition.

Choice:
Consolidated schema/builder.go and schema/table.go into a single database/schema.go file
to reduce package fragmentation and simplify imports.

Implementation:
- ColumnKind: enumeration of supported column types.
- Column: struct representing a single column definition with modifier chaining.
- Table: struct holding an ordered list of Column definitions for a single table.
- Builder: wraps contract.Tx to execute CREATE/DROP TABLE DDL atomically.
*/
package database

import (
	"fmt"
	"strings"

	"github.com/charledeon77/gostack-framework/framework/contract"
)

// ColumnKind identifies the semantic data category of a column definition.
type ColumnKind int

const (
	KindID        ColumnKind = iota // Auto-increment primary key
	KindString                      // VARCHAR(255)
	KindInteger                     // INT
	KindBoolean                     // TINYINT(1) / BOOLEAN
	KindText                        // TEXT
	KindTimestamp                   // DATETIME / TIMESTAMPTZ
)

// Column represents a single database column definition.
type Column struct {
	name       string
	kind       ColumnKind
	isNullable bool
	isUnique   bool
	hasDefault bool
	defaultVal any
}

// Nullable marks this column as allowing NULL values.
func (c *Column) Nullable() *Column { c.isNullable = true; return c }

// Unique adds a UNIQUE constraint to this column.
func (c *Column) Unique() *Column { c.isUnique = true; return c }

// Default sets a default value for this column.
func (c *Column) Default(val any) *Column { c.hasDefault = true; c.defaultVal = val; return c }

// ForeignKey represents a FOREIGN KEY constraint on a column (PAR-07).
type ForeignKey struct {
	column    string
	refTable  string
	refColumn string
	onDelete  string
	onUpdate  string
}

// References sets the referenced column name on the target table.
func (fk *ForeignKey) References(col string) *ForeignKey {
	fk.refColumn = col
	return fk
}

// On sets the referenced table name.
func (fk *ForeignKey) On(table string) *ForeignKey {
	fk.refTable = table
	return fk
}

func normalizeFKAction(action string) string {
	switch strings.ToUpper(strings.TrimSpace(action)) {
	case "CASCADE":
		return "CASCADE"
	case "SET NULL":
		return "SET NULL"
	case "RESTRICT":
		return "RESTRICT"
	case "NO ACTION":
		return "NO ACTION"
	case "SET DEFAULT":
		return "SET DEFAULT"
	default:
		return ""
	}
}

// OnDelete sets the ON DELETE referential action (CASCADE, SET NULL, RESTRICT, NO ACTION, SET DEFAULT).
func (fk *ForeignKey) OnDelete(action string) *ForeignKey {
	fk.onDelete = normalizeFKAction(action)
	return fk
}

// OnUpdate sets the ON UPDATE referential action (CASCADE, SET NULL, RESTRICT, NO ACTION, SET DEFAULT).
func (fk *ForeignKey) OnUpdate(action string) *ForeignKey {
	fk.onUpdate = normalizeFKAction(action)
	return fk
}

type indexDef struct {
	columns []string
	unique  bool
}

// Table holds the full ordered list of column definitions for a CREATE TABLE statement.
type Table struct {
	columns  []*Column
	indexes  []indexDef
	foreigns []*ForeignKey
	driver   string
}

// NewTable constructs a fresh Table definition bound to a specific driver.
func NewTable(driver string) *Table { return &Table{driver: driver} }

// Index registers a non-unique index on one or more columns (PAR-07).
func (t *Table) Index(columns ...string) *Table {
	if len(columns) > 0 {
		t.indexes = append(t.indexes, indexDef{columns: columns, unique: false})
	}
	return t
}

// UniqueIndex registers a composite or single-column UNIQUE index (PAR-07).
func (t *Table) UniqueIndex(columns ...string) *Table {
	if len(columns) > 0 {
		t.indexes = append(t.indexes, indexDef{columns: columns, unique: true})
	}
	return t
}

// Foreign registers a FOREIGN KEY constraint on the given column (PAR-07).
func (t *Table) Foreign(column string) *ForeignKey {
	fk := &ForeignKey{column: column}
	t.foreigns = append(t.foreigns, fk)
	return fk
}

// ID appends a driver-aware auto-incrementing primary key column.
func (t *Table) ID() *Column {
	col := &Column{name: "id", kind: KindID}
	t.columns = append(t.columns, col)
	return col
}

// String appends a VARCHAR(255) column.
func (t *Table) String(name string) *Column {
	col := &Column{name: name, kind: KindString}
	t.columns = append(t.columns, col)
	return col
}

// Integer appends an INTEGER column.
func (t *Table) Integer(name string) *Column {
	col := &Column{name: name, kind: KindInteger}
	t.columns = append(t.columns, col)
	return col
}

// Boolean appends a BOOLEAN column.
func (t *Table) Boolean(name string) *Column {
	col := &Column{name: name, kind: KindBoolean}
	t.columns = append(t.columns, col)
	return col
}

// Text appends a TEXT column.
func (t *Table) Text(name string) *Column {
	col := &Column{name: name, kind: KindText}
	t.columns = append(t.columns, col)
	return col
}

// Timestamp appends a TIMESTAMP / DATETIME column.
func (t *Table) Timestamp(name string) *Column {
	col := &Column{name: name, kind: KindTimestamp}
	t.columns = append(t.columns, col)
	return col
}

// Timestamps appends the standard created_at and updated_at columns.
func (t *Table) Timestamps() {
	t.columns = append(t.columns,
		&Column{name: "created_at", kind: KindTimestamp},
		&Column{name: "updated_at", kind: KindTimestamp, isNullable: true},
	)
}

// Compile translates the full column and foreign-key list into a driver-aware CREATE TABLE SQL string.
func (t *Table) Compile(tableName string) string {
	var clauses []string
	for _, col := range t.columns {
		compiled := t.compileColumn(col)
		if compiled == "" {
			continue // skip columns with invalid names (already guarded in Builder.Create)
		}
		clauses = append(clauses, compiled)
	}
	for _, fk := range t.foreigns {
		if !identRegex.MatchString(fk.column) || !tableRegex.MatchString(fk.refTable) || !identRegex.MatchString(fk.refColumn) {
			continue
		}
		stmt := fmt.Sprintf("FOREIGN KEY (%s) REFERENCES %s(%s)", fk.column, fk.refTable, fk.refColumn)
		if fk.onDelete != "" {
			stmt += " ON DELETE " + fk.onDelete
		}
		if fk.onUpdate != "" {
			stmt += " ON UPDATE " + fk.onUpdate
		}
		clauses = append(clauses, stmt)
	}
	return fmt.Sprintf("CREATE TABLE IF NOT EXISTS %s (\n\t%s\n)", tableName, strings.Join(clauses, ",\n\t"))
}

// CompileIndexes generates driver-aware CREATE [UNIQUE] INDEX statements for all registered indexes (PAR-07).
func (t *Table) CompileIndexes(tableName string) []string {
	if !tableRegex.MatchString(tableName) {
		return nil
	}
	var stmts []string
	for _, idx := range t.indexes {
		validCols := make([]string, 0, len(idx.columns))
		for _, c := range idx.columns {
			if identRegex.MatchString(c) {
				validCols = append(validCols, c)
			}
		}
		if len(validCols) == 0 {
			continue
		}
		prefix := "idx"
		kind := "INDEX"
		if idx.unique {
			prefix = "uniq"
			kind = "UNIQUE INDEX"
		}
		idxName := fmt.Sprintf("%s_%s_%s", prefix, tableName, strings.Join(validCols, "_"))
		if t.driver == "mysql" {
			stmts = append(stmts, fmt.Sprintf("CREATE %s %s ON %s (%s)", kind, idxName, tableName, strings.Join(validCols, ", ")))
		} else {
			stmts = append(stmts, fmt.Sprintf("CREATE %s IF NOT EXISTS %s ON %s (%s)", kind, idxName, tableName, strings.Join(validCols, ", ")))
		}
	}
	return stmts
}

func (t *Table) compileColumn(col *Column) string {
	// F-209: validate column name against identifier regex before emitting DDL.
	if !identRegex.MatchString(col.name) {
		return ""
	}
	var sb strings.Builder
	sb.WriteString(col.name)
	sb.WriteString(" ")

	switch col.kind {
	case KindID:
		if t.driver == "postgres" || t.driver == "cockroach" || t.driver == "cockroachdb" {
			sb.WriteString("BIGSERIAL PRIMARY KEY")
		} else if t.driver == "sqlite" || t.driver == "sqlite3" {
			sb.WriteString("INTEGER PRIMARY KEY AUTOINCREMENT")
		} else {
			sb.WriteString("BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY")
		}
		return sb.String()
	case KindString:
		sb.WriteString("VARCHAR(255)")
	case KindInteger:
		sb.WriteString("INT")
	case KindBoolean:
		if t.driver == "postgres" || t.driver == "cockroach" || t.driver == "cockroachdb" {
			sb.WriteString("BOOLEAN")
		} else {
			sb.WriteString("TINYINT(1)")
		}
	case KindText:
		sb.WriteString("TEXT")
	case KindTimestamp:
		if t.driver == "postgres" || t.driver == "cockroach" || t.driver == "cockroachdb" {
			sb.WriteString("TIMESTAMPTZ")
		} else {
			sb.WriteString("DATETIME")
		}
	}

	if !col.isNullable {
		sb.WriteString(" NOT NULL")
	} else {
		sb.WriteString(" NULL")
	}

	if col.hasDefault {
		// F-210, F-211: emit unquoted literals for numeric/boolean; escape single-quotes for strings.
		switch col.kind {
		case KindBoolean, KindInteger:
			sb.WriteString(fmt.Sprintf(" DEFAULT %v", col.defaultVal))
		default:
			escaped := strings.ReplaceAll(fmt.Sprintf("%v", col.defaultVal), "'", "''")
			sb.WriteString(fmt.Sprintf(" DEFAULT '%s'", escaped))
		}
	}

	if col.isUnique {
		sb.WriteString(" UNIQUE")
	}

	return sb.String()
}

// Builder wraps a contract.Tx to execute DDL operations atomically within a database transaction.
type Builder struct {
	tx     contract.Tx
	driver string
}

// NewBuilder constructs a Schema Builder bound to an active transaction and a driver name.
func NewBuilder(tx contract.Tx, driver string) *Builder {
	return &Builder{tx: tx, driver: driver}
}

// Create compiles and executes a CREATE TABLE statement along with any registered indexes.
func (b *Builder) Create(tableName string, fn func(*Table)) error {
	// F-207: validate table name before using it in DDL.
	if !tableRegex.MatchString(tableName) {
		return fmt.Errorf("[Grapher] invalid table name %q", tableName)
	}
	tbl := NewTable(b.driver)
	fn(tbl)
	ddl := tbl.Compile(tableName)
	if err := b.tx.Exec(ddl); err != nil {
		return fmt.Errorf("[Grapher] Create table '%s' failed: %w", tableName, err)
	}
	for _, idxDDL := range tbl.CompileIndexes(tableName) {
		if err := b.tx.Exec(idxDDL); err != nil {
			return fmt.Errorf("[Grapher] Create index on '%s' failed: %w", tableName, err)
		}
	}
	return nil
}

// DropColumn removes a column from an existing table across Postgres, MySQL, and SQLite (PAR-07).
func (b *Builder) DropColumn(tableName, columnName string) error {
	if !tableRegex.MatchString(tableName) {
		return fmt.Errorf("[Grapher] invalid table name %q for DropColumn", tableName)
	}
	if !identRegex.MatchString(columnName) {
		return fmt.Errorf("[Grapher] invalid column name %q for DropColumn", columnName)
	}
	ddl := fmt.Sprintf("ALTER TABLE %s DROP COLUMN %s", tableName, columnName)
	if err := b.tx.Exec(ddl); err != nil {
		return fmt.Errorf("[Grapher] DropColumn '%s.%s' failed: %w", tableName, columnName, err)
	}
	return nil
}

// RenameColumn renames an existing column across Postgres, MySQL, and SQLite (PAR-07).
func (b *Builder) RenameColumn(tableName, from, to string) error {
	if !tableRegex.MatchString(tableName) {
		return fmt.Errorf("[Grapher] invalid table name %q for RenameColumn", tableName)
	}
	if !identRegex.MatchString(from) || !identRegex.MatchString(to) {
		return fmt.Errorf("[Grapher] invalid column name %q -> %q for RenameColumn", from, to)
	}
	ddl := fmt.Sprintf("ALTER TABLE %s RENAME COLUMN %s TO %s", tableName, from, to)
	if err := b.tx.Exec(ddl); err != nil {
		return fmt.Errorf("[Grapher] RenameColumn '%s.%s' -> '%s' failed: %w", tableName, from, to, err)
	}
	return nil
}

// AddIndex creates an index on an existing table (PAR-07).
func (b *Builder) AddIndex(tableName string, unique bool, columns ...string) error {
	if !tableRegex.MatchString(tableName) {
		return fmt.Errorf("[Grapher] invalid table name %q for AddIndex", tableName)
	}
	if len(columns) == 0 {
		return fmt.Errorf("[Grapher] AddIndex requires at least one column")
	}
	tbl := NewTable(b.driver)
	if unique {
		tbl.UniqueIndex(columns...)
	} else {
		tbl.Index(columns...)
	}
	stmts := tbl.CompileIndexes(tableName)
	if len(stmts) == 0 {
		return fmt.Errorf("[Grapher] AddIndex: invalid column name(s) %v", columns)
	}
	for _, stmt := range stmts {
		if err := b.tx.Exec(stmt); err != nil {
			return fmt.Errorf("[Grapher] AddIndex on '%s' failed: %w", tableName, err)
		}
	}
	return nil
}

// DropIndex removes an index by name in a driver-aware manner (PAR-07).
func (b *Builder) DropIndex(tableName, indexName string) error {
	if !tableRegex.MatchString(tableName) {
		return fmt.Errorf("[Grapher] invalid table name %q for DropIndex", tableName)
	}
	if !identRegex.MatchString(indexName) {
		return fmt.Errorf("[Grapher] invalid index name %q for DropIndex", indexName)
	}
	var ddl string
	if b.driver == "mysql" {
		ddl = fmt.Sprintf("DROP INDEX %s ON %s", indexName, tableName)
	} else {
		ddl = fmt.Sprintf("DROP INDEX IF EXISTS %s", indexName)
	}
	if err := b.tx.Exec(ddl); err != nil {
		return fmt.Errorf("[Grapher] DropIndex '%s' failed: %w", indexName, err)
	}
	return nil
}

// Drop executes a DROP TABLE IF EXISTS statement for the given table name.
func (b *Builder) Drop(tableName string) error {
	// F-208: validate table name before using it in DDL.
	if !tableRegex.MatchString(tableName) {
		return fmt.Errorf("[Grapher] invalid table name %q for DROP", tableName)
	}
	ddl := fmt.Sprintf("DROP TABLE IF EXISTS %s", tableName)
	if err := b.tx.Exec(ddl); err != nil {
		return fmt.Errorf("[Grapher] Drop table '%s' failed: %w", tableName, err)
	}
	return nil
}

// Exec executes a raw SQL statement against the active transaction database.
func (b *Builder) Exec(sql string, args ...any) error {
	if err := b.tx.Exec(sql, args...); err != nil {
		return fmt.Errorf("[Grapher] Exec query failed: %w", err)
	}
	return nil
}

// Raw executes a raw SQL statement against the active transaction database.
func (b *Builder) Raw(sql string) error {
	if err := b.tx.Exec(sql); err != nil {
		return fmt.Errorf("[Grapher] Raw query failed: %w", err)
	}
	return nil
}
