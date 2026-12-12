# whaa2sqlite

A Windows command-line tool that converts `HEMAKTIE.MDB`, the database of
HEMAKTIE.EXE, to SQLite and back. It handles exactly what that database
uses (see `../HEMAKTIE/schema.jet`) and stops with an error on anything
else: another column type, a unique or descending index, or a primary key
that is not a single COUNTER column.

It reads and writes the MDB through the Microsoft Access ODBC driver
(`github.com/alexbrainman/odbc`), and writes SQLite with the pure-Go
`modernc.org/sqlite`. It needs no cgo and no DLLs besides the ODBC driver.

## Build

On Windows, with Go installed:

    make            build whaa2sqlite.exe
    make test       run the tests
    make clean      delete whaa2sqlite.exe

From Linux or macOS (cross-compiles the same 32-bit Windows program):

    ./make.sh           build whaa2sqlite.exe
    ./make.sh test      run the tests natively (the MDB side needs Windows)
    ./make.sh clean     delete whaa2sqlite.exe

Build it **32-bit**. `HEMAKTIE.MDB` is a Jet 1.x file (Access 1.x). Only the
old 32-bit Jet 4.0 driver, "Microsoft Access Driver (\*.mdb)", which comes
with Windows, can open Jet 1.x/2.x files. The newer ACE driver
("Microsoft Access Driver (\*.mdb, \*.accdb)", from Office or the Access
Database Engine) can't open them, and neither can any 64-bit driver.

## Use

    whaa2sqlite HEMAKTIE.MDB hemaktie.sqlite      MDB    -> SQLite
    whaa2sqlite hemaktie.sqlite NEW.MDB           SQLite -> new MDB

An input ending in `.mdb` is converted to SQLite; anything else to MDB.

| option | meaning |
|---|---|
| `-f` | overwrite an existing output file |
| `-q` | print only errors |

### MDB → SQLite

Every user table (all but `MSys*`) becomes a SQLite table with its rows,
primary key and indexes. Values are stored like this:

| Jet | SQLite |
|---|---|
| COUNTER, BYTE, SHORT, LONG | INTEGER (the COUNTER primary key becomes `INTEGER PRIMARY KEY AUTOINCREMENT`) |
| BIT (Yes/No) | 1 / 0 |
| CURRENCY, DOUBLE | REAL (currency rounded to 4 decimals) |
| DATETIME | text `YYYY-MM-DD HH:MM:SS` |
| TEXT(n), MEMO | text (decoded from code page 1252) |

The original Jet definitions are kept in `_mdb_tables`, `_mdb_columns`
and `_mdb_indexes`, so that converting back recreates the same types,
text lengths, default values and index names.

Column default values (HEMAKTIE gives most numeric columns the default 0)
matter: the program adds rows that set only some columns and relies on Jet
to fill in the rest. The Access driver does not report defaults and may not
read the system tables, so they are observed instead. In a scratch copy of
the MDB (in the temp folder, deleted afterwards), each table gets one row
that sets only its COUNTER (or, in Texter, a text column), and the values
Jet fills in for the number and Yes/No columns are their defaults.
The source file is not changed. The defaults also become `DEFAULT`
clauses in the SQLite tables, so rows added in SQLite get them too.

### SQLite → MDB

The output is always a new file, built from scratch:

* A new, empty MDB is created with the ODBC driver, in Jet 2.0 (Access 2.0)
  format with the Swedish/Finnish sort order of the original. The driver
  can't create Jet 1.x files; HEMAKTIE's Jet 2.0 engine
  (`MSAJT200.DLL`) reads Jet 2.0. The sort order decides how `ORDER BY`
  sorts å, ä and ö.
* Every table listed in `_mdb_tables` is created from `_mdb_columns` and
  `_mdb_indexes`, with its primary key, indexes and default values, and
  its rows are inserted with their ids. Rows can be added, changed and
  deleted in SQLite; tables and columns added there are not converted.
* The file is built as `OUTPUT.tmp.mdb` and renamed to `OUTPUT.mdb` only
  when every table has been written, so a failed run leaves nothing
  half-written. An existing output is only replaced with `-f`.
* Each table's AutoNumber continues from its highest id + 1.

Values are checked against the Jet type before writing. A number too big
for BYTE/SHORT, text longer than TEXT(n) or an unreadable date stops the
conversion and names the row and column. Dates are written
`YYYY-MM-DD HH:MM:SS` or `YYYY-MM-DD`; numbers with a decimal point.

## Notes

* What a new MDB does not get from the original: Access-only field
  properties (descriptions, display formats, captions), validation rules,
  and "allow zero length = no" on text fields. The driver can't set them
  on a Jet 2.0 file. HEMAKTIE.EXE does not depend on them.
* Rows are inserted in transactions of 500 rows, to stay under Jet's
  `MaxLocksPerFile` limit.
* Tested under Wine with MDAC 2.8 and Jet 4.0 SP8 installed (the
  `~/.wine-hemeko` prefix), on the real HEMAKTIE.MDB. Wine's own odbc32
  fails because the odbc package sets `SQL_ATTR_CP_MATCH`, so the prefix
  needs the native odbc32. mdbtools' ODBC driver can't be used: it can't
  read Jet 1.x and can't write.

      WINEPREFIX=~/.wine-hemeko wine whaa2sqlite.exe HEMAKTIE.MDB hemaktie.sqlite

  A new MDB built from the SQLite file was tested with HEMAKTIE.EXE (16-bit,
  patched Wine build): it shows the same portfolios, holdings and quotes as
  with the original, and a quote it adds is stored the same way (defaults
  filled in), apart from its id.

* `go test ./...` runs on any OS. It covers the type mapping, value
  conversion and the SQLite side. Opening an MDB needs Windows and the
  Access ODBC driver.

## License

MIT; see [LICENSE](LICENSE).
