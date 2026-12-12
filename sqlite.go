package main

import (
	"database/sql"
	"fmt"

	_ "modernc.org/sqlite"
)

// The SQLite file keeps the Jet definition of each table in these tables, so
// that converting back recreates the same Jet types, sizes, defaults and
// indexes.
const metaDDL = `
CREATE TABLE _mdb_tables (
  ordinal    INTEGER NOT NULL,
  table_name TEXT NOT NULL PRIMARY KEY
);
CREATE TABLE _mdb_columns (
  table_name    TEXT NOT NULL,
  ordinal       INTEGER NOT NULL,
  column_name   TEXT NOT NULL,
  jet_type      TEXT NOT NULL,
  not_null      INTEGER NOT NULL,
  default_value TEXT,
  PRIMARY KEY (table_name, column_name)
);
CREATE TABLE _mdb_indexes (
  table_name  TEXT NOT NULL,
  index_name  TEXT NOT NULL,
  is_primary  INTEGER NOT NULL,
  ordinal     INTEGER NOT NULL,
  column_name TEXT NOT NULL,
  PRIMARY KEY (table_name, index_name, ordinal)
);
`

func openSQLite(path string) (*sql.DB, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

// writeSQLiteSchema creates the tables, indexes and metadata for tables in an
// empty SQLite database.
func writeSQLiteSchema(tx *sql.Tx, tables []*Table) error {
	if _, err := tx.Exec(metaDDL); err != nil {
		return fmt.Errorf("creating metadata tables: %w", err)
	}
	for ti, t := range tables {
		if _, err := tx.Exec(sqliteCreateTable(t)); err != nil {
			return fmt.Errorf("creating table %s: %w", t.Name, err)
		}
		for _, q := range sqliteCreateIndexes(t) {
			if _, err := tx.Exec(q); err != nil {
				return fmt.Errorf("creating index on %s: %w", t.Name, err)
			}
		}
		if _, err := tx.Exec(`INSERT INTO _mdb_tables VALUES (?, ?)`, ti+1, t.Name); err != nil {
			return err
		}
		for ci, c := range t.Columns {
			if _, err := tx.Exec(`INSERT INTO _mdb_columns VALUES (?, ?, ?, ?, ?, ?)`,
				t.Name, ci+1, c.Name, c.jetDecl(), c.NotNull, c.Default); err != nil {
				return err
			}
		}
		for _, ix := range t.Indexes {
			for i, col := range ix.Columns {
				if _, err := tx.Exec(`INSERT INTO _mdb_indexes VALUES (?, ?, ?, ?, ?)`,
					t.Name, ix.Name, ix.Primary, i+1, col); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// readSQLiteSchema returns the tables of a SQLite database made by
// convertToSQLite, from the Jet definitions in its _mdb_* tables.
func readSQLiteSchema(db *sql.DB) ([]*Table, error) {
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE name = '_mdb_columns'`).Scan(&n); err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, fmt.Errorf("the SQLite file has no _mdb_columns table; it was not made by whaa2sqlite")
	}

	var tables []*Table
	byName := map[string]*Table{}
	if err := queryEach(db, `SELECT table_name FROM _mdb_tables ORDER BY ordinal`, func(r []any) error {
		t := &Table{Name: toText(r[0])}
		tables = append(tables, t)
		byName[t.Name] = t
		return nil
	}); err != nil {
		return nil, err
	}
	table := func(name, from string) (*Table, error) {
		if t := byName[name]; t != nil {
			return t, nil
		}
		return nil, fmt.Errorf("%s names table %s, which is not in _mdb_tables", from, name)
	}

	if err := queryEach(db, `SELECT table_name, column_name, jet_type, not_null, default_value
		FROM _mdb_columns ORDER BY table_name, ordinal`, func(r []any) error {
		t, err := table(toText(r[0]), "_mdb_columns")
		if err != nil {
			return err
		}
		c := Column{Name: toText(r[1])}
		if c.Type, c.Size, err = parseJetType(toText(r[2])); err != nil {
			return fmt.Errorf("_mdb_columns %s.%s: %w", t.Name, c.Name, err)
		}
		if c.NotNull, err = toBool(r[3]); err != nil {
			return err
		}
		if r[4] != nil && c.hasDefault() {
			d := toText(r[4])
			c.Default = &d
		}
		t.Columns = append(t.Columns, c)
		return nil
	}); err != nil {
		return nil, err
	}

	if err := queryEach(db, `SELECT table_name, index_name, is_primary, column_name
		FROM _mdb_indexes ORDER BY rowid`, func(r []any) error {
		t, err := table(toText(r[0]), "_mdb_indexes")
		if err != nil {
			return err
		}
		name := toText(r[1])
		if n := len(t.Indexes); n == 0 || t.Indexes[n-1].Name != name {
			p, err := toBool(r[2])
			if err != nil {
				return err
			}
			t.Indexes = append(t.Indexes, Index{Name: name, Primary: p})
		}
		ix := &t.Indexes[len(t.Indexes)-1]
		ix.Columns = append(ix.Columns, toText(r[3]))
		return nil
	}); err != nil {
		return nil, err
	}

	for _, t := range tables {
		if len(t.Columns) == 0 {
			return nil, fmt.Errorf("_mdb_columns has no columns for table %s", t.Name)
		}
		if err := t.check(); err != nil {
			return nil, err
		}
	}
	return tables, nil
}

// queryEach runs q and calls fn with the values of each row.
func queryEach(db *sql.DB, q string, fn func([]any) error) error {
	rows, err := db.Query(q)
	if err != nil {
		return err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return err
	}
	vals := make([]any, len(cols))
	ptrs := make([]any, len(cols))
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	for rows.Next() {
		if err := rows.Scan(ptrs...); err != nil {
			return err
		}
		if err := fn(vals); err != nil {
			return err
		}
	}
	return rows.Err()
}
