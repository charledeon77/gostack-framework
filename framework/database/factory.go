/*
Purpose:
This file implements GoStack's generic model Factory (DX-02) for deterministic test
data generation, state overrides, sequences, and relation-aware database seeding.

Philosophy:
Factories replace brittle hand-written INSERT statements in tests and seeders with
type-safe Go builders that support sequential uniqueness, state variants, and
post-creation relationship hooks.
*/
package database

import (
	"fmt"
	"reflect"
	"strings"
	"sync/atomic"

	"github.com/charledeon77/gostack-framework/framework/contract"
)

// Factory builds and optionally persists model instances of type T (DX-02).
type Factory[T any] struct {
	define        func(seq int64) T
	states        []func(*T, int64)
	afterCreating []func(contract.Database, *T) error
	db            contract.Database
	table         string
	seq           *int64
}

// NewFactory creates a model Factory driven by the given generator function.
// seq increments atomically from 1 across Make/Create calls.
func NewFactory[T any](define func(seq int64) T) *Factory[T] {
	var counter int64
	return &Factory[T]{
		define: define,
		seq:    &counter,
	}
}

func (f *Factory[T]) clone() *Factory[T] {
	statesCopy := make([]func(*T, int64), len(f.states))
	copy(statesCopy, f.states)
	hooksCopy := make([]func(contract.Database, *T) error, len(f.afterCreating))
	copy(hooksCopy, f.afterCreating)
	return &Factory[T]{
		define:        f.define,
		states:        statesCopy,
		afterCreating: hooksCopy,
		db:            f.db,
		table:         f.table,
		seq:           f.seq,
	}
}

// State returns a derived Factory that applies the given state mutator after define.
func (f *Factory[T]) State(fn func(*T, int64)) *Factory[T] {
	c := f.clone()
	if fn != nil {
		c.states = append(c.states, fn)
	}
	return c
}

// WithDB returns a derived Factory bound to a database handle and target table name.
func (f *Factory[T]) WithDB(db contract.Database, table string) *Factory[T] {
	c := f.clone()
	c.db = db
	c.table = table
	return c
}

// AfterCreating registers a relation-aware hook invoked after each persisted record.
func (f *Factory[T]) AfterCreating(fn func(db contract.Database, item *T) error) *Factory[T] {
	c := f.clone()
	if fn != nil {
		c.afterCreating = append(c.afterCreating, fn)
	}
	return c
}

// Make constructs a single in-memory instance of T without persisting it.
func (f *Factory[T]) Make() T {
	seq := atomic.AddInt64(f.seq, 1)
	item := f.define(seq)
	for _, st := range f.states {
		st(&item, seq)
	}
	return item
}

// MakeMany constructs n in-memory instances of T without persisting them.
func (f *Factory[T]) MakeMany(n int) []T {
	if n <= 0 {
		return nil
	}
	out := make([]T, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, f.Make())
	}
	return out
}

// Create builds a single instance of T, inserts it into the bound table, and runs AfterCreating hooks.
func (f *Factory[T]) Create() (T, error) {
	var zero T
	if f.db == nil || f.table == "" {
		return zero, fmt.Errorf("factory: WithDB(db, table) must be configured before Create")
	}
	item := f.Make()
	row := structToFactoryRow(&item)
	if len(row) == 0 {
		return zero, fmt.Errorf("factory: no insertable db-tagged fields found on %T", item)
	}
	id, err := New(f.db, f.table).InsertGetId(row)
	if err != nil {
		return zero, err
	}
	assignInsertedID(&item, id)
	for _, hook := range f.afterCreating {
		if err := hook(f.db, &item); err != nil {
			return item, err
		}
	}
	return item, nil
}

// CreateMany builds and persists n instances of T.
func (f *Factory[T]) CreateMany(n int) ([]T, error) {
	if n <= 0 {
		return nil, nil
	}
	out := make([]T, 0, n)
	for i := 0; i < n; i++ {
		item, err := f.Create()
		if err != nil {
			return out, err
		}
		out = append(out, item)
	}
	return out, nil
}

func structToFactoryRow(ptr any) map[string]any {
	v := reflect.ValueOf(ptr)
	if v.Kind() == reflect.Ptr {
		v = v.Elem()
	}
	t := v.Type()
	row := make(map[string]any)
	for i := 0; i < t.NumField(); i++ {
		sf := t.Field(i)
		if !sf.IsExported() {
			continue
		}
		if sf.Tag.Get("rel") != "" {
			continue
		}
		col := sf.Tag.Get("db")
		if col == "-" {
			continue
		}
		if col == "" {
			col = strings.ToLower(sf.Name)
		}
		fv := v.Field(i)
		if col == "id" && fv.IsZero() {
			continue
		}
		row[col] = fv.Interface()
	}
	return row
}

func assignInsertedID(ptr any, id int64) {
	if id <= 0 {
		return
	}
	v := reflect.ValueOf(ptr)
	if v.Kind() == reflect.Ptr {
		v = v.Elem()
	}
	t := v.Type()
	for i := 0; i < t.NumField(); i++ {
		sf := t.Field(i)
		if !sf.IsExported() {
			continue
		}
		col := sf.Tag.Get("db")
		if col == "" {
			col = strings.ToLower(sf.Name)
		}
		if col == "id" {
			fv := v.Field(i)
			if fv.CanSet() && fv.IsZero() {
				switch fv.Kind() {
				case reflect.Int, reflect.Int64, reflect.Int32:
					fv.SetInt(id)
				case reflect.Uint, reflect.Uint64, reflect.Uint32:
					fv.SetUint(uint64(id))
				}
			}
			return
		}
	}
}
