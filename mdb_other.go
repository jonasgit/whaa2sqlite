//go:build !windows

package main

import "errors"

// The Access ODBC driver exists only on Windows. These stubs let the
// platform-independent code build and be tested elsewhere.

var errNoODBC = errors.New("reading and writing MDB files needs the Microsoft Access ODBC driver, which exists only on Windows")

type mdbDB struct{}

func openMDB(path string, readOnly bool) (*mdbDB, error) { return nil, errNoODBC }
func createMDB(path string) error                        { return errNoODBC }

func (m *mdbDB) Close() error                                                   { return errNoODBC }
func (m *mdbDB) Exec(q string) error                                            { return errNoODBC }
func (m *mdbDB) Tables() ([]*Table, error)                                      { return nil, errNoODBC }
func (m *mdbDB) ReadRows(t *Table, fn func([]any) error) error                  { return errNoODBC }
func (m *mdbDB) Insert(t *Table, next func() ([]any, bool, error)) (int, error) { return 0, errNoODBC }
