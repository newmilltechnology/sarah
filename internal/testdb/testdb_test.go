package testdb

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

type fakeQuery struct {
	rows    [][]string
	err     error
	scanErr error
}

type fakeDB struct {
	queries    []fakeQuery
	queryCount int
	execCount  int
	statements []string
	execErr    error
}

func (f *fakeDB) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	f.statements = append(f.statements, sql)
	if f.queryCount >= len(f.queries) {
		return nil, errors.New("fake DB: unexpected query")
	}
	q := f.queries[f.queryCount]
	f.queryCount++
	if q.err != nil {
		return nil, q.err
	}
	return &fakeRows{rows: q.rows, scanErr: q.scanErr}, nil
}

func (f *fakeDB) Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error) {
	f.statements = append(f.statements, sql)
	f.execCount++
	if f.execErr != nil {
		return pgconn.CommandTag{}, f.execErr
	}
	return pgconn.CommandTag{}, nil
}

type fakeRows struct {
	rows    [][]string
	index   int
	scanErr error
}

func (r *fakeRows) Close() {}

func (r *fakeRows) Err() error { return nil }

func (r *fakeRows) CommandTag() pgconn.CommandTag { return pgconn.CommandTag{} }

func (r *fakeRows) FieldDescriptions() []pgconn.FieldDescription { return nil }

func (r *fakeRows) Next() bool {
	if r.index >= len(r.rows) {
		return false
	}
	r.index++
	return true
}

func (r *fakeRows) Scan(dest ...any) error {
	if r.scanErr != nil {
		return r.scanErr
	}
	row := r.rows[r.index-1]
	for i := range dest {
		if i >= len(row) {
			return errors.New("fake rows: scan destination out of range")
		}
		p, ok := dest[i].(*string)
		if !ok {
			return errors.New("fake rows: unsupported scan destination")
		}
		*p = row[i]
	}
	return nil
}

func (r *fakeRows) Values() ([]any, error) { return nil, nil }

func (r *fakeRows) RawValues() [][]byte { return nil }

func (r *fakeRows) OID(i int) uint32 { return 0 }

func (r *fakeRows) Conn() *pgx.Conn { return nil }

func (r *fakeRows) TypeMap() *pgtype.Map { return nil }

func TestResetRejectsWrongDatabase(t *testing.T) {
	db := &fakeDB{queries: []fakeQuery{{rows: [][]string{{"newmill_dev"}}}}}

	err := Reset(context.Background(), db)
	if !errors.Is(err, ErrNotTestDatabase) {
		t.Fatalf("Reset on a non-test database returned %v; want ErrNotTestDatabase", err)
	}
	if db.queryCount != 1 {
		t.Errorf("Reset ran %d queries after the wrong database; want 1", db.queryCount)
	}
	if db.execCount != 0 {
		t.Errorf("Reset ran %d DROP statements after the wrong database; want 0", db.execCount)
	}
}

func TestResetDoesNothingWhenNoTables(t *testing.T) {
	db := &fakeDB{queries: []fakeQuery{
		{rows: [][]string{{"newmill_test"}}},
		{rows: [][]string{}},
	}}

	if err := Reset(context.Background(), db); err != nil {
		t.Fatalf("Reset on an empty test database: %v", err)
	}
	if db.queryCount != 2 {
		t.Errorf("Reset ran %d queries; want 2", db.queryCount)
	}
	if db.execCount != 0 {
		t.Errorf("Reset ran %d DROP statements on an empty schema; want 0", db.execCount)
	}
}

func TestResetQuotesEveryTableName(t *testing.T) {
	db := &fakeDB{queries: []fakeQuery{
		{rows: [][]string{{"newmill_test"}}},
		{rows: [][]string{
			{"plain"},
			{"MixedCase"},
			{`quote"name`},
		}},
	}}

	if err := Reset(context.Background(), db); err != nil {
		t.Fatalf("Reset: %v", err)
	}
	if db.execCount != 1 {
		t.Fatalf("Reset ran %d DROP statements; want 1", db.execCount)
	}
	const want = `DROP TABLE IF EXISTS "plain", "MixedCase", "quote""name" CASCADE`
	if got := db.statements[len(db.statements)-1]; got != want {
		t.Errorf("DROP statement = %q; want %q", got, want)
	}
}

func TestResetWrapsStepErrors(t *testing.T) {
	stepErr := errors.New("synthetic step failure")

	t.Run("check database", func(t *testing.T) {
		db := &fakeDB{queries: []fakeQuery{{err: stepErr}}}
		err := Reset(context.Background(), db)
		if !errors.Is(err, stepErr) {
			t.Errorf("Reset error = %v; want the wrapped query error", err)
		}
		if !strings.Contains(err.Error(), "check database") {
			t.Errorf("Reset error = %q; want the step name check database", err.Error())
		}
		if db.execCount != 0 {
			t.Errorf("Reset ran %d DROP statements after the check failed; want 0", db.execCount)
		}
	})

	t.Run("list tables", func(t *testing.T) {
		db := &fakeDB{queries: []fakeQuery{
			{rows: [][]string{{"newmill_test"}}},
			{err: stepErr},
		}}
		err := Reset(context.Background(), db)
		if !errors.Is(err, stepErr) {
			t.Errorf("Reset error = %v; want the wrapped query error", err)
		}
		if !strings.Contains(err.Error(), "list tables") {
			t.Errorf("Reset error = %q; want the step name list tables", err.Error())
		}
		if db.execCount != 0 {
			t.Errorf("Reset ran %d DROP statements after listing failed; want 0", db.execCount)
		}
	})

	t.Run("drop tables", func(t *testing.T) {
		db := &fakeDB{
			queries: []fakeQuery{
				{rows: [][]string{{"newmill_test"}}},
				{rows: [][]string{{"plain"}}},
			},
			execErr: stepErr,
		}
		err := Reset(context.Background(), db)
		if !errors.Is(err, stepErr) {
			t.Errorf("Reset error = %v; want the wrapped exec error", err)
		}
		if !strings.Contains(err.Error(), "drop tables") {
			t.Errorf("Reset error = %q; want the step name drop tables", err.Error())
		}
		if db.execCount != 1 {
			t.Errorf("Reset ran %d DROP statements when one was expected; want 1", db.execCount)
		}
	})
}
