package main

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func strp(s string) *string { return &s }

// hemaktieTables returns tables of HEMAKTIE.MDB (see schema.jet), with the
// defaults the file defines.
func hemaktieTables() []*Table {
	return []*Table{
		{
			Name: "Kurser",
			Columns: []Column{
				{Name: "KursID", Type: jetCounter},
				{Name: "AktieID", Type: jetLong, Default: strp("0")},
				{Name: "Datum", Type: jetDateTime},
				{Name: "Kurs", Type: jetCurrency, Default: strp("0")},
				{Name: "Högsta", Type: jetCurrency},
				{Name: "Lägsta", Type: jetCurrency},
				{Name: "Volym", Type: jetLong},
				{Name: "Typ", Type: jetByte},
			},
			Indexes: []Index{
				{Name: "PrimaryKey", Primary: true, Columns: []string{"KursID"}},
				{Name: "AID", Columns: []string{"AktieID"}},
			},
		},
		{
			Name: "Aktier",
			Columns: []Column{
				{Name: "AktieID", Type: jetCounter},
				{Name: "Namn", Type: jetText, Size: 50},
				{Name: "Anteckningar", Type: jetMemo},
				{Name: "Svensk", Type: jetBit, NotNull: true, Default: strp("1")},
				{Name: "LarmUpp", Type: jetCurrency},
				{Name: "Typ", Type: jetDouble},
			},
			Indexes: []Index{
				{Name: "PrimaryKey", Primary: true, Columns: []string{"AktieID"}},
			},
		},
		{
			Name: "Texter",
			Columns: []Column{
				{Name: "Typ", Type: jetShort, Default: strp("0")},
				{Name: "Text1", Type: jetText, Size: 100},
				{Name: "Text2", Type: jetText, Size: 50},
			},
		},
	}
}

func TestJetDDL(t *testing.T) {
	tabs := hemaktieTables()
	got := jetCreateTable(tabs[0])
	want := "CREATE TABLE [Kurser] ([KursID] COUNTER, [AktieID] LONG DEFAULT 0, [Datum] DATETIME, [Kurs] CURRENCY DEFAULT 0, " +
		"[Högsta] CURRENCY, [Lägsta] CURRENCY, [Volym] LONG, [Typ] BYTE, CONSTRAINT [PrimaryKey] PRIMARY KEY ([KursID]))"
	if got != want {
		t.Errorf("jetCreateTable:\n got %s\nwant %s", got, want)
	}
	if got, want := jetCreateTable(tabs[1]), "[Svensk] BIT DEFAULT Yes NOT NULL"; !strings.Contains(got, want) {
		t.Errorf("jetCreateTable(Aktier) = %s, want it to contain %s", got, want)
	}
	if got, want := jetCreateTable(tabs[2]), "CREATE TABLE [Texter] ([Typ] SHORT DEFAULT 0, [Text1] TEXT(100), [Text2] TEXT(50))"; got != want {
		t.Errorf("jetCreateTable(Texter):\n got %s\nwant %s", got, want)
	}
	if got, want := sqliteCreateTable(tabs[0]), `"KursID" INTEGER PRIMARY KEY AUTOINCREMENT`; !strings.Contains(got, want) {
		t.Errorf("sqliteCreateTable(Kurser) = %s, want it to contain %s", got, want)
	}
	bad := &Table{Name: "X", Columns: []Column{{Name: "a", Type: jetLong}},
		Indexes: []Index{{Name: "PrimaryKey", Primary: true, Columns: []string{"a"}}}}
	if bad.check() == nil {
		t.Error("check accepted a primary key that is not a COUNTER")
	}
	if got, want := sqliteCreateTable(tabs[1]), `"Svensk" BOOLEAN NOT NULL DEFAULT 1`; !strings.Contains(got, want) {
		t.Errorf("sqliteCreateTable(Aktier) = %s, want it to contain %s", got, want)
	}
	idx := jetCreateIndexes(tabs[0])
	if len(idx) != 1 || idx[0] != "CREATE INDEX [AID] ON [Kurser] ([AktieID])" {
		t.Errorf("jetCreateIndexes: %q", idx)
	}
}

func TestSQLiteSchemaRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.sqlite")
	db, err := openSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	tabs := hemaktieTables()
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err := writeSQLiteSchema(tx, tabs); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	got, err := readSQLiteSchema(db)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(tabs) {
		t.Fatalf("got %d tables, want %d", len(got), len(tabs))
	}
	for i := range got {
		if !reflect.DeepEqual(got[i], tabs[i]) {
			t.Errorf("schema changed in the round trip:\n got %+v\nwant %+v", *got[i], *tabs[i])
		}
	}

	// Tables that _mdb_tables does not list are not converted.
	if _, err := db.Exec(`CREATE TABLE Ny (id INTEGER)`); err != nil {
		t.Fatal(err)
	}
	if got, err = readSQLiteSchema(db); err != nil || len(got) != len(tabs) {
		t.Errorf("with an extra table: %d tables, %v", len(got), err)
	}
}

func TestValueRoundTrip(t *testing.T) {
	when := time.Date(1994, 10, 25, 13, 5, 9, 0, time.Local)
	cases := []struct {
		col  Column
		odbc any // as the ODBC driver returns it
		lite any // as stored in SQLite
	}{
		{Column{Type: jetCounter}, int32(8986), int64(8986)},
		{Column{Type: jetByte}, int32(255), int64(255)},
		{Column{Type: jetBit}, true, int64(1)},
		{Column{Type: jetBit}, false, int64(0)},
		{Column{Type: jetCurrency}, 0.7, 0.7},
		{Column{Type: jetCurrency}, 12.34566, 12.3457},
		{Column{Type: jetDouble}, -3.25, -3.25},
		{Column{Type: jetDateTime}, when, "1994-10-25 13:05:09"},
		{Column{Type: jetText, Size: 50}, "Lägsta", "Lägsta"},
		{Column{Type: jetText, Size: 50}, []byte("F\xf6rs\xe4kring \x80"), "Försäkring €"},
		{Column{Type: jetMemo}, nil, nil},
	}
	for _, c := range cases {
		got, err := mdbToSQLite(&c.col, c.odbc)
		if err != nil || !reflect.DeepEqual(got, c.lite) {
			t.Errorf("mdbToSQLite(%s, %#v) = %#v, %v; want %#v", c.col.Type, c.odbc, got, err, c.lite)
		}
	}

	back := []struct {
		col  Column
		lite any
		want any
	}{
		{Column{Type: jetCounter}, int64(5), int64(5)},
		{Column{Type: jetLong}, 7.0, int64(7)},
		{Column{Type: jetShort}, "12", int64(12)},
		{Column{Type: jetBit}, int64(1), true},
		{Column{Type: jetBit}, int64(0), false},
		{Column{Type: jetCurrency}, "9.5", 9.5},
		{Column{Type: jetCurrency}, int64(9), 9.0},
		{Column{Type: jetDateTime}, "1994-10-25 13:05:09", when},
		{Column{Type: jetDateTime}, "1994-10-25", time.Date(1994, 10, 25, 0, 0, 0, 0, time.Local)},
		{Column{Type: jetDateTime}, time.Date(1994, 10, 25, 13, 5, 9, 0, time.UTC), when},
		{Column{Type: jetText, Size: 5}, int64(42), "42"},
		{Column{Type: jetMemo}, nil, nil},
	}
	for _, c := range back {
		got, err := sqliteToMDB(&c.col, c.lite)
		if err != nil || !reflect.DeepEqual(got, c.want) {
			t.Errorf("sqliteToMDB(%s, %#v) = %#v, %v; want %#v", c.col.Type, c.lite, got, err, c.want)
		}
	}

	bad := []struct {
		col  Column
		lite any
	}{
		{Column{Type: jetByte}, int64(256)},
		{Column{Type: jetShort}, int64(40000)},
		{Column{Type: jetLong}, 1.5},
		{Column{Type: jetText, Size: 3}, "abcd"},
		{Column{Type: jetDateTime}, "igår"},
		{Column{Type: jetCurrency}, "9,5"},
	}
	for _, c := range bad {
		if got, err := sqliteToMDB(&c.col, c.lite); err == nil {
			t.Errorf("sqliteToMDB(%s, %#v) = %#v, want an error", c.col.Type, c.lite, got)
		}
	}
}
