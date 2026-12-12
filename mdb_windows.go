package main

import (
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"unsafe"

	"github.com/alexbrainman/odbc"
	"github.com/alexbrainman/odbc/api"
)

// driver is the 32-bit Jet 4.0 Access driver that comes with Windows. It is
// the only one that opens Jet 1.x/2.x files such as HEMAKTIE.MDB.
const driver = "Microsoft Access Driver (*.mdb)"

// The catalog functions are not wrapped by the odbc/api package, so they are
// called directly from the driver manager.
var (
	modODBC32          = syscall.NewLazyDLL("odbc32.dll")
	procSQLTablesW     = modODBC32.NewProc("SQLTablesW")
	procSQLColumnsW    = modODBC32.NewProc("SQLColumnsW")
	procSQLStatisticsW = modODBC32.NewProc("SQLStatisticsW")

	modODBCCP32              = syscall.NewLazyDLL("odbccp32.dll")
	procSQLConfigDataSourceW = modODBCCP32.NewProc("SQLConfigDataSourceW")
	procSQLInstallerErrorW   = modODBCCP32.NewProc("SQLInstallerErrorW")
)

const (
	sqlIndexAll  = 1 // SQLStatistics: all indexes
	sqlQuick     = 0 // SQLStatistics: cardinality need not be exact
	sqlTableStat = 0 // SQLStatistics TYPE of the row describing the table
	odbcAddDSN   = 1 // SQLConfigDataSource request
)

type mdbDB struct {
	connStr string
	db      *sql.DB
}

func openMDB(path string, readOnly bool) (*mdbDB, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	m := &mdbDB{connStr: fmt.Sprintf("Driver={%s};DBQ=%s;", driver, abs)}
	if readOnly {
		m.connStr += "ReadOnly=1;"
	} else {
		// ANSI-92 mode, needed for DEFAULT in CREATE TABLE.
		m.connStr += "ExtendedAnsiSQL=1;"
	}
	m.db, err = sql.Open("odbc", m.connStr)
	if err != nil {
		return nil, err
	}
	// One connection, so that statements and transactions share it.
	m.db.SetMaxOpenConns(1)
	if err := m.db.Ping(); err != nil {
		m.db.Close()
		return nil, fmt.Errorf("opening %s with the ODBC driver %q: %w", abs, driver, err)
	}
	return m, nil
}

func (m *mdbDB) Close() error { return m.db.Close() }

func (m *mdbDB) Exec(q string) error {
	_, err := m.db.Exec(q)
	return err
}

// Tables lists the user tables with their columns and indexes, using the
// ODBC catalog functions. System tables (MSys*) are left out.
func (m *mdbDB) Tables() ([]*Table, error) {
	c, err := catalogConnect(m.connStr)
	if err != nil {
		return nil, err
	}
	defer c.close()

	tt := utf16("TABLE")
	rows, err := c.query("SQLTablesW", func(h api.SQLHSTMT) api.SQLRETURN {
		return callRet(procSQLTablesW, uintptr(h), 0, 0, 0, 0, 0, 0,
			uintptr(unsafe.Pointer(&tt[0])), uintptr(len(tt)-1))
	})
	if err != nil {
		return nil, err
	}
	var tables []*Table
	for _, r := range rows {
		name := r.str(3)
		if strings.HasPrefix(strings.ToUpper(name), "MSYS") {
			continue
		}
		t := &Table{Name: name}
		if err := c.columns(t); err != nil {
			return nil, fmt.Errorf("reading columns of %s: %w", name, err)
		}
		if err := c.indexes(t); err != nil {
			return nil, fmt.Errorf("reading indexes of %s: %w", name, err)
		}
		if err := t.check(); err != nil {
			return nil, err
		}
		tables = append(tables, t)
	}
	if len(tables) == 0 {
		return nil, errors.New("the database has no tables")
	}
	return tables, nil
}

// ReadRows calls fn with the values of each row of t, in primary key order
// when the table has one.
func (m *mdbDB) ReadRows(t *Table, fn func([]any) error) error {
	names := make([]string, len(t.Columns))
	for i, c := range t.Columns {
		names[i] = c.Name
	}
	q := fmt.Sprintf("SELECT %s FROM %s", columnList(names, quoteJet), quoteJet(t.Name))
	if pk := t.primaryKey(); pk != nil {
		q += " ORDER BY " + columnList(pk.Columns, quoteJet)
	}
	rows, err := m.db.Query(q)
	if err != nil {
		return err
	}
	defer rows.Close()
	vals := make([]any, len(names))
	ptrs := make([]any, len(names))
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

// batchSize is how many rows are inserted per transaction. Jet keeps a lock
// per changed page until commit; small batches stay under MaxLocksPerFile.
const batchSize = 500

// Insert adds rows to t. next is called until it returns false; the values
// it returns line up with t.Columns. NULLs are written as the literal NULL
// rather than as a parameter, because the Access driver is picky about the
// SQL type given for a NULL parameter.
func (m *mdbDB) Insert(t *Table, next func() ([]any, bool, error)) (int, error) {
	names := make([]string, len(t.Columns))
	for i, c := range t.Columns {
		names[i] = c.Name
	}
	prefix := fmt.Sprintf("INSERT INTO %s (%s) VALUES (", quoteJet(t.Name), columnList(names, quoteJet))

	var tx *sql.Tx
	// One prepared statement per pattern of NULL columns.
	stmts := map[string]*sql.Stmt{}
	closeAll := func() {
		for k, s := range stmts {
			s.Close()
			delete(stmts, k)
		}
	}
	defer func() {
		closeAll()
		if tx != nil {
			tx.Rollback()
		}
	}()

	mask := make([]byte, len(names))
	ph := make([]string, len(names))
	n := 0
	for {
		vals, ok, err := next()
		if err != nil {
			return n, err
		}
		if !ok {
			break
		}
		if tx == nil {
			if tx, err = m.db.Begin(); err != nil {
				return n, err
			}
		}
		args := make([]any, 0, len(vals))
		for i, v := range vals {
			if v == nil {
				mask[i], ph[i] = 'N', "NULL"
			} else {
				mask[i], ph[i] = 'P', "?"
				args = append(args, v)
			}
		}
		st, ok := stmts[string(mask)]
		if !ok {
			if st, err = tx.Prepare(prefix + strings.Join(ph, ", ") + ")"); err != nil {
				return n, err
			}
			stmts[string(mask)] = st
		}
		if _, err := st.Exec(args...); err != nil {
			return n, fmt.Errorf("row %d: %w", n+1, err)
		}
		n++
		if n%batchSize == 0 {
			closeAll()
			err := tx.Commit()
			tx = nil
			if err != nil {
				return n, err
			}
		}
	}
	closeAll()
	if tx != nil {
		err := tx.Commit()
		tx = nil
		if err != nil {
			return n, err
		}
	}
	return n, nil
}

// createMDB makes a new, empty database file with the ODBC installer, in
// Jet 2.0 (Access 2.0) format, which HEMAKTIE.EXE's Jet engine reads, and
// with the Swedish/Finnish sort order of the original, which decides how
// ORDER BY sorts å, ä and ö.
func createMDB(path string) error {
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	// Attributes are NUL-separated and end with two NULs.
	attrs := utf16(fmt.Sprintf("CREATE_DBV2=\"%s\" Swedish/Finnish\x00", abs))
	drv := utf16(driver)
	r, _, _ := procSQLConfigDataSourceW.Call(0, odbcAddDSN,
		uintptr(unsafe.Pointer(&drv[0])), uintptr(unsafe.Pointer(&attrs[0])))
	if r != 0 {
		return nil
	}
	var msgs []string
	for i := 1; i <= 8; i++ {
		var code uint32
		buf := make([]uint16, 512)
		var l uint16
		ret, _, _ := procSQLInstallerErrorW.Call(uintptr(i), uintptr(unsafe.Pointer(&code)),
			uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), uintptr(unsafe.Pointer(&l)))
		if int16(ret) != api.SQL_SUCCESS && int16(ret) != api.SQL_SUCCESS_WITH_INFO {
			break
		}
		msgs = append(msgs, syscall.UTF16ToString(buf))
	}
	return fmt.Errorf("creating %s with the ODBC driver %q failed: %s", abs, driver, strings.Join(msgs, "; "))
}

// utf16 returns s as a NUL-terminated UTF-16 string.
func utf16(s string) []uint16 { return api.StringToUTF16(s) }

func callRet(p *syscall.LazyProc, args ...uintptr) api.SQLRETURN {
	r, _, _ := p.Call(args...)
	return api.SQLRETURN(int16(r))
}

// catalogConn is a plain ODBC connection used only for catalog calls,
// which database/sql cannot make.
type catalogConn struct {
	env api.SQLHENV
	dbc api.SQLHDBC
}

func catalogConnect(connStr string) (*catalogConn, error) {
	var env api.SQLHANDLE
	if ret := api.SQLAllocHandle(api.SQL_HANDLE_ENV, api.SQLHANDLE(api.SQL_NULL_HANDLE), &env); odbc.IsError(ret) {
		return nil, errors.New("SQLAllocHandle(ENV) failed")
	}
	c := &catalogConn{env: api.SQLHENV(env)}
	if ret := api.SQLSetEnvUIntPtrAttr(c.env, api.SQL_ATTR_ODBC_VERSION, api.SQL_OV_ODBC3, 0); odbc.IsError(ret) {
		c.close()
		return nil, odbc.NewError("SQLSetEnvAttr", c.env)
	}
	var dbc api.SQLHANDLE
	if ret := api.SQLAllocHandle(api.SQL_HANDLE_DBC, env, &dbc); odbc.IsError(ret) {
		c.close()
		return nil, odbc.NewError("SQLAllocHandle", c.env)
	}
	c.dbc = api.SQLHDBC(dbc)
	b := utf16(connStr)
	ret := api.SQLDriverConnect(c.dbc, 0, (*api.SQLWCHAR)(unsafe.Pointer(&b[0])), api.SQL_NTS,
		nil, 0, nil, api.SQL_DRIVER_NOPROMPT)
	if odbc.IsError(ret) {
		err := odbc.NewError("SQLDriverConnect", c.dbc)
		api.SQLFreeHandle(api.SQL_HANDLE_DBC, api.SQLHANDLE(c.dbc))
		c.dbc = 0
		c.close()
		return nil, err
	}
	return c, nil
}

func (c *catalogConn) close() {
	if c.dbc != 0 {
		api.SQLDisconnect(c.dbc)
		api.SQLFreeHandle(api.SQL_HANDLE_DBC, api.SQLHANDLE(c.dbc))
	}
	if c.env != 0 {
		api.SQLFreeHandle(api.SQL_HANDLE_ENV, api.SQLHANDLE(c.env))
	}
}

// catRow is one row of a catalog result set; nil marks NULL.
type catRow []*string

// str returns column n (1-based), or "" for NULL.
func (r catRow) str(n int) string {
	if r[n-1] != nil {
		return *r[n-1]
	}
	return ""
}

func (r catRow) isNull(n int) bool { return r[n-1] == nil }

func (r catRow) int(n int) int {
	v, _ := strconv.Atoi(strings.TrimSpace(r.str(n)))
	return v
}

// query runs a catalog function and returns every row as text.
func (c *catalogConn) query(name string, call func(api.SQLHSTMT) api.SQLRETURN) ([]catRow, error) {
	var hs api.SQLHANDLE
	if ret := api.SQLAllocHandle(api.SQL_HANDLE_STMT, api.SQLHANDLE(c.dbc), &hs); odbc.IsError(ret) {
		return nil, odbc.NewError("SQLAllocHandle", c.dbc)
	}
	h := api.SQLHSTMT(hs)
	defer api.SQLFreeHandle(api.SQL_HANDLE_STMT, hs)
	if ret := call(h); odbc.IsError(ret) {
		return nil, odbc.NewError(name, h)
	}
	var ncols api.SQLSMALLINT
	if ret := api.SQLNumResultCols(h, &ncols); odbc.IsError(ret) {
		return nil, odbc.NewError("SQLNumResultCols", h)
	}
	var out []catRow
	buf := make([]uint16, 1024)
	for {
		ret := api.SQLFetch(h)
		if ret == api.SQL_NO_DATA {
			break
		}
		if odbc.IsError(ret) {
			return nil, odbc.NewError("SQLFetch", h)
		}
		row := make(catRow, ncols)
		for i := 0; i < int(ncols); i++ {
			var ind api.SQLLEN
			ret := api.SQLGetData(h, api.SQLUSMALLINT(i+1), api.SQL_C_WCHAR,
				api.SQLPOINTER(unsafe.Pointer(&buf[0])), api.SQLLEN(len(buf)*2), &ind)
			if odbc.IsError(ret) {
				return nil, odbc.NewError("SQLGetData", h)
			}
			if ind == api.SQL_NULL_DATA {
				continue
			}
			s := syscall.UTF16ToString(buf)
			row[i] = &s
		}
		out = append(out, row)
	}
	return out, nil
}

// columns fills in t.Columns from SQLColumns.
func (c *catalogConn) columns(t *Table) error {
	tn := utf16(t.Name)
	rows, err := c.query("SQLColumnsW", func(h api.SQLHSTMT) api.SQLRETURN {
		return callRet(procSQLColumnsW, uintptr(h), 0, 0, 0, 0,
			uintptr(unsafe.Pointer(&tn[0])), uintptr(len(tn)-1), 0, 0)
	})
	if err != nil {
		return err
	}
	for _, r := range rows {
		// The table name is a search pattern ("_" matches any character),
		// so keep only the rows of this table.
		if r.str(3) != t.Name {
			continue
		}
		col := Column{Name: r.str(4), NotNull: r.int(11) == 0}
		if col.Type, err = jetTypeFromODBC(r.str(6)); err != nil {
			return fmt.Errorf("column %s: %w", col.Name, err)
		}
		if col.Type == jetText {
			col.Size = r.int(7)
		}
		t.Columns = append(t.Columns, col)
	}
	if len(t.Columns) == 0 {
		return errors.New("the driver returned no columns")
	}
	return nil
}

// indexes fills in t.Indexes from SQLStatistics. The Access driver does not
// support SQLPrimaryKeys; Access names the primary key index "PrimaryKey".
// The rows come ordered by index name and column position.
func (c *catalogConn) indexes(t *Table) error {
	tn := utf16(t.Name)
	rows, err := c.query("SQLStatisticsW", func(h api.SQLHSTMT) api.SQLRETURN {
		return callRet(procSQLStatisticsW, uintptr(h), 0, 0, 0, 0,
			uintptr(unsafe.Pointer(&tn[0])), uintptr(len(tn)-1), sqlIndexAll, sqlQuick)
	})
	if err != nil {
		return err
	}
	for _, r := range rows {
		if r.str(3) != t.Name || r.int(7) == sqlTableStat || r.isNull(6) {
			continue
		}
		name := r.str(6)
		primary := name == "PrimaryKey"
		if !primary && r.int(4) == 0 {
			return fmt.Errorf("unique index %s is not supported", name)
		}
		if r.str(10) == "D" {
			return fmt.Errorf("descending index %s is not supported", name)
		}
		if n := len(t.Indexes); n == 0 || t.Indexes[n-1].Name != name {
			t.Indexes = append(t.Indexes, Index{Name: name, Primary: primary})
		}
		ix := &t.Indexes[len(t.Indexes)-1]
		ix.Columns = append(ix.Columns, r.str(9))
	}
	return nil
}

// jetTypeFromODBC maps the TYPE_NAME the Access driver reports to a Jet type.
func jetTypeFromODBC(typeName string) (string, error) {
	switch typeName {
	case "COUNTER":
		return jetCounter, nil
	case "VARCHAR":
		return jetText, nil
	case "LONGCHAR":
		return jetMemo, nil
	case "BIT":
		return jetBit, nil
	case "BYTE":
		return jetByte, nil
	case "SMALLINT":
		return jetShort, nil
	case "INTEGER":
		return jetLong, nil
	case "CURRENCY":
		return jetCurrency, nil
	case "DOUBLE":
		return jetDouble, nil
	case "DATETIME":
		return jetDateTime, nil
	}
	return "", fmt.Errorf("type %s is not supported", typeName)
}
