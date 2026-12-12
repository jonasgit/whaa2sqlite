package main

import (
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

type options struct {
	force bool // overwrite an existing output file
	log   io.Writer
}

func (o *options) logf(format string, args ...any) {
	if o.log != nil {
		fmt.Fprintf(o.log, format+"\n", args...)
	}
}

// checkOutput refuses to overwrite out unless -f was given.
func checkOutput(out string, o *options) error {
	if _, err := os.Stat(out); err == nil && !o.force {
		return fmt.Errorf("%s already exists (use -f to overwrite it)", out)
	}
	return nil
}

// convertToSQLite copies every user table of the MDB file in into a new
// SQLite database out.
func convertToSQLite(in, out string, o *options) (err error) {
	if _, err := os.Stat(in); err != nil {
		return err
	}
	if err := checkOutput(out, o); err != nil {
		return err
	}
	if err := os.Remove(out); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}

	m, err := openMDB(in, true)
	if err != nil {
		return err
	}
	defer m.Close()
	tables, err := m.Tables()
	if err != nil {
		return fmt.Errorf("reading the table list: %w", err)
	}
	if err := probeDefaults(in, tables); err != nil {
		return err
	}

	sdb, err := openSQLite(out)
	if err != nil {
		return err
	}
	defer func() {
		sdb.Close()
		if err != nil {
			os.Remove(out)
		}
	}()
	tx, err := sdb.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := writeSQLiteSchema(tx, tables); err != nil {
		return err
	}
	for _, t := range tables {
		names := make([]string, len(t.Columns))
		ph := make([]string, len(t.Columns))
		for i, c := range t.Columns {
			names[i] = c.Name
			ph[i] = "?"
		}
		st, err := tx.Prepare(fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s)",
			quoteSQLite(t.Name), columnList(names, quoteSQLite), strings.Join(ph, ", ")))
		if err != nil {
			return err
		}
		n := 0
		args := make([]any, len(t.Columns))
		err = m.ReadRows(t, func(vals []any) error {
			n++
			for i := range t.Columns {
				v, err := mdbToSQLite(&t.Columns[i], vals[i])
				if err != nil {
					return fmt.Errorf("row %d, column %s: %w", n, t.Columns[i].Name, err)
				}
				args[i] = v
			}
			if _, err := st.Exec(args...); err != nil {
				return fmt.Errorf("row %d: %w", n, err)
			}
			return nil
		})
		st.Close()
		if err != nil {
			return fmt.Errorf("table %s: %w", t.Name, err)
		}
		o.logf("%-20s %7d rows", t.Name, n)
	}
	return tx.Commit()
}

// probeDefaults finds the default values of the number and Yes/No columns.
// The Access driver does not report defaults and may not read the system
// tables, so they are observed instead: in a scratch copy of the MDB, each
// table is emptied and given a row that sets only one column, and the values
// Jet fills in for the other columns are their defaults. The copy is
// deleted afterwards; the source file is not changed.
func probeDefaults(in string, tables []*Table) error {
	f, err := os.CreateTemp("", "whaa2sqlite-*.mdb")
	if err != nil {
		return err
	}
	tmp := f.Name()
	f.Close()
	defer func() {
		os.Remove(tmp)
		os.Remove(strings.TrimSuffix(tmp, ".mdb") + ".ldb")
	}()
	if err := copyFile(in, tmp); err != nil {
		return err
	}
	m, err := openMDB(tmp, false)
	if err != nil {
		return fmt.Errorf("opening a scratch copy to read default values: %w", err)
	}
	defer m.Close()
	for _, t := range tables {
		if err := probeTable(m, t); err != nil {
			return fmt.Errorf("reading the default values of %s: %w", t.Name, err)
		}
	}
	return nil
}

// probeTable inserts a row that sets only the first column whose default is
// not kept (a COUNTER to 1, a text or date to NULL) and reads the defaults
// from it.
func probeTable(m *mdbDB, t *Table) error {
	anchor, value := -1, ""
	for i, c := range t.Columns {
		if !c.hasDefault() {
			anchor, value = i, "NULL"
			if c.Type == jetCounter {
				value = "1"
			}
			break
		}
	}
	if anchor < 0 {
		return errors.New("every column is a number or Yes/No; no column to set in the probe row")
	}
	del := "DELETE FROM " + quoteJet(t.Name)
	if err := m.Exec(del); err != nil {
		return err
	}
	if err := m.Exec(fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s)",
		quoteJet(t.Name), quoteJet(t.Columns[anchor].Name), value)); err != nil {
		return err
	}
	return m.ReadRows(t, func(vals []any) error {
		for i := range t.Columns {
			c := &t.Columns[i]
			if !c.hasDefault() || vals[i] == nil {
				continue
			}
			v, err := mdbToSQLite(c, vals[i])
			if err != nil {
				return err
			}
			d := toText(v)
			c.Default = &d
		}
		return nil
	})
}

func copyFile(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(to)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// convertToMDB writes the tables of the SQLite database in into a new MDB
// file out. The file is created empty with the ODBC driver, and each table
// is created from the Jet definitions stored in the SQLite file.
func convertToMDB(in, out string, o *options) error {
	if _, err := os.Stat(in); err != nil {
		return err
	}
	if err := checkOutput(out, o); err != nil {
		return err
	}
	sdb, err := openSQLite(in)
	if err != nil {
		return err
	}
	defer sdb.Close()
	tables, err := readSQLiteSchema(sdb)
	if err != nil {
		return fmt.Errorf("reading the SQLite schema: %w", err)
	}

	// The database is built in a new, empty work file, which replaces out
	// only when every table has been written. A failed run leaves out as
	// it was.
	base := strings.TrimSuffix(out, ".mdb")
	work := base + ".tmp.mdb"
	removeWork := func() {
		os.Remove(work)
		os.Remove(base + ".tmp.ldb")
	}
	removeWork()
	if err := createMDB(work); err != nil {
		return err
	}
	m, err := openMDB(work, false)
	if err != nil {
		removeWork()
		return err
	}
	err = fillMDB(m, sdb, tables, o)
	if cerr := m.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		removeWork()
		return err
	}
	if err := os.Rename(work, out); err != nil {
		return fmt.Errorf("replacing %s: %w (the converted database is in %s)", out, err, work)
	}
	o.logf("wrote %s", out)
	return nil
}

// fillMDB creates the tables in the new, empty MDB m and copies the rows.
func fillMDB(m *mdbDB, sdb *sql.DB, tables []*Table, o *options) error {
	for _, t := range tables {
		if err := m.Exec(jetCreateTable(t)); err != nil {
			return fmt.Errorf("creating table %s: %w\n%s", t.Name, err, jetCreateTable(t))
		}
		for _, q := range jetCreateIndexes(t) {
			if err := m.Exec(q); err != nil {
				return fmt.Errorf("creating index on %s: %w\n%s", t.Name, err, q)
			}
		}
		n, err := copyRowsToMDB(sdb, m, t)
		if err != nil {
			return fmt.Errorf("table %s: %w", t.Name, err)
		}
		o.logf("%-20s %7d rows", t.Name, n)
	}
	return nil
}

func copyRowsToMDB(sdb *sql.DB, m *mdbDB, t *Table) (int, error) {
	names := make([]string, len(t.Columns))
	for i, c := range t.Columns {
		names[i] = c.Name
	}
	q := fmt.Sprintf("SELECT %s FROM %s", columnList(names, quoteSQLite), quoteSQLite(t.Name))
	if pk := t.primaryKey(); pk != nil {
		q += " ORDER BY " + columnList(pk.Columns, quoteSQLite)
	}
	rows, err := sdb.Query(q)
	if err != nil {
		return 0, err
	}
	defer rows.Close()

	raw := make([]any, len(t.Columns))
	ptrs := make([]any, len(t.Columns))
	for i := range raw {
		ptrs[i] = &raw[i]
	}
	n := 0
	next := func() ([]any, bool, error) {
		if !rows.Next() {
			return nil, false, rows.Err()
		}
		n++
		if err := rows.Scan(ptrs...); err != nil {
			return nil, false, err
		}
		vals := make([]any, len(t.Columns))
		for i := range t.Columns {
			v, err := sqliteToMDB(&t.Columns[i], raw[i])
			if err != nil {
				return nil, false, fmt.Errorf("row %d, column %s: %w", n, t.Columns[i].Name, err)
			}
			vals[i] = v
		}
		return vals, true, nil
	}
	return m.Insert(t, next)
}
