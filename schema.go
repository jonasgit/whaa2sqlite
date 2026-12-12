package main

import (
	"fmt"
	"strings"
)

// The Jet column types HEMAKTIE.MDB uses, as written in Jet SQL DDL.
const (
	jetCounter  = "COUNTER"
	jetText     = "TEXT"
	jetMemo     = "MEMO"
	jetBit      = "BIT"
	jetByte     = "BYTE"
	jetShort    = "SHORT"
	jetLong     = "LONG"
	jetCurrency = "CURRENCY"
	jetDouble   = "DOUBLE"
	jetDateTime = "DATETIME"
)

// Column describes one column of a Jet table.
type Column struct {
	Name    string
	Type    string // one of the jet* constants
	Size    int    // length of TEXT columns, 0 otherwise
	NotNull bool
	// Default is the default value of a number or Yes/No column in its
	// SQLite form ("0", or "1" for Yes), or nil for none.
	Default *string
}

// Index describes one index of a Jet table. The primary key is a single
// COUNTER column; other indexes are not unique.
type Index struct {
	Name    string
	Primary bool
	Columns []string
}

// Table describes a Jet table.
type Table struct {
	Name    string
	Columns []Column
	Indexes []Index
}

func (t *Table) primaryKey() *Index {
	for i := range t.Indexes {
		if t.Indexes[i].Primary {
			return &t.Indexes[i]
		}
	}
	return nil
}

// check reports a primary key the converter does not handle.
func (t *Table) check() error {
	pk := t.primaryKey()
	if pk == nil {
		return nil
	}
	if len(pk.Columns) == 1 {
		for _, c := range t.Columns {
			if c.Name == pk.Columns[0] && c.Type == jetCounter {
				return nil
			}
		}
	}
	return fmt.Errorf("table %s: the primary key is not a single COUNTER column", t.Name)
}

// jetDecl returns the column type as written in Jet DDL.
func (c Column) jetDecl() string {
	if c.Type == jetText {
		return fmt.Sprintf("TEXT(%d)", c.Size)
	}
	return c.Type
}

// sqliteDecl returns the column type used in the SQLite table. The names are
// chosen so that SQLite gives each column the right type affinity.
func (c Column) sqliteDecl() string {
	switch c.Type {
	case jetCounter, jetByte, jetShort, jetLong:
		return "INTEGER"
	case jetBit:
		return "BOOLEAN"
	case jetCurrency, jetDouble:
		return "REAL"
	case jetDateTime:
		return "DATETIME"
	case jetText:
		return fmt.Sprintf("VARCHAR(%d)", c.Size)
	}
	return "TEXT"
}

// hasDefault tells whether default values of the column's type are kept.
func (c Column) hasDefault() bool {
	switch c.Type {
	case jetBit, jetByte, jetShort, jetLong, jetCurrency, jetDouble:
		return true
	}
	return false
}

// jetDefault returns the DEFAULT literal for Jet DDL, or "".
func (c Column) jetDefault() string {
	if c.Default == nil {
		return ""
	}
	if c.Type == jetBit {
		if *c.Default == "1" {
			return "Yes"
		}
		return "No"
	}
	return *c.Default
}

func quoteJet(name string) string { return "[" + name + "]" }

func quoteSQLite(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

func columnList(names []string, quote func(string) string) string {
	q := make([]string, len(names))
	for i, n := range names {
		q[i] = quote(n)
	}
	return strings.Join(q, ", ")
}

// jetCreateTable returns the Jet DDL that creates t with its primary key.
func jetCreateTable(t *Table) string {
	var parts []string
	for _, c := range t.Columns {
		s := quoteJet(c.Name) + " " + c.jetDecl()
		if d := c.jetDefault(); d != "" {
			s += " DEFAULT " + d
		}
		if c.NotNull && c.Type != jetCounter {
			s += " NOT NULL"
		}
		parts = append(parts, s)
	}
	if pk := t.primaryKey(); pk != nil {
		parts = append(parts, fmt.Sprintf("CONSTRAINT %s PRIMARY KEY (%s)",
			quoteJet(pk.Name), columnList(pk.Columns, quoteJet)))
	}
	return fmt.Sprintf("CREATE TABLE %s (%s)", quoteJet(t.Name), strings.Join(parts, ", "))
}

// jetCreateIndexes returns the Jet DDL for the indexes of t other than the
// primary key.
func jetCreateIndexes(t *Table) []string {
	var out []string
	for _, ix := range t.Indexes {
		if !ix.Primary {
			out = append(out, fmt.Sprintf("CREATE INDEX %s ON %s (%s)",
				quoteJet(ix.Name), quoteJet(t.Name), columnList(ix.Columns, quoteJet)))
		}
	}
	return out
}

// sqliteCreateTable returns the SQLite DDL for t. The COUNTER primary key
// becomes INTEGER PRIMARY KEY AUTOINCREMENT, so that rows added in SQLite get
// new ids the way Jet would give them.
func sqliteCreateTable(t *Table) string {
	pk := ""
	if ix := t.primaryKey(); ix != nil {
		pk = ix.Columns[0]
	}
	var parts []string
	for _, c := range t.Columns {
		s := quoteSQLite(c.Name) + " " + c.sqliteDecl()
		if c.Name == pk {
			s += " PRIMARY KEY AUTOINCREMENT"
		} else if c.NotNull {
			s += " NOT NULL"
		}
		if c.Default != nil {
			s += " DEFAULT " + *c.Default
		}
		parts = append(parts, s)
	}
	return fmt.Sprintf("CREATE TABLE %s (\n  %s\n)", quoteSQLite(t.Name), strings.Join(parts, ",\n  "))
}

// sqliteCreateIndexes returns the SQLite DDL for the indexes of t other than
// the primary key. SQLite index names are global, so they get the table name
// as a prefix; the Jet name is kept in the _mdb_indexes table.
func sqliteCreateIndexes(t *Table) []string {
	var out []string
	for _, ix := range t.Indexes {
		if !ix.Primary {
			out = append(out, fmt.Sprintf("CREATE INDEX %s ON %s (%s)",
				quoteSQLite(t.Name+"_"+ix.Name), quoteSQLite(t.Name), columnList(ix.Columns, quoteSQLite)))
		}
	}
	return out
}

// parseJetType turns a type written by jetDecl, such as "TEXT(50)", into a
// type and size.
func parseJetType(decl string) (typ string, size int, err error) {
	if _, err := fmt.Sscanf(decl, "TEXT(%d)", &size); err == nil {
		return jetText, size, nil
	}
	switch decl {
	case jetCounter, jetMemo, jetBit, jetByte, jetShort, jetLong, jetCurrency, jetDouble, jetDateTime:
		return decl, 0, nil
	}
	return "", 0, fmt.Errorf("unknown Jet type %q", decl)
}
