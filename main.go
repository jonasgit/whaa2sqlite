// Command whaa2sqlite converts HEMAKTIE.MDB, the database of HEMAKTIE.EXE,
// to a SQLite database and back, through the Microsoft Access ODBC driver.
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func usage() {
	fmt.Fprintf(os.Stderr, `Usage:
  whaa2sqlite [-f] [-q] INPUT.mdb OUTPUT.sqlite    MDB to SQLite
  whaa2sqlite [-f] [-q] INPUT.sqlite OUTPUT.mdb    SQLite to MDB

An INPUT ending in .mdb is converted to SQLite; anything else to MDB.
SQLite to MDB always creates a new, empty MDB (Access 2.0 format, Swedish/
Finnish sort order) and creates every table in it from the Jet definitions
kept in the SQLite file.

Options:
`)
	flag.PrintDefaults()
}

func main() {
	o := &options{log: os.Stdout}
	quiet := flag.Bool("q", false, "print only errors")
	flag.BoolVar(&o.force, "f", false, "overwrite an existing output file")
	flag.Usage = usage
	flag.Parse()
	if flag.NArg() != 2 {
		usage()
		os.Exit(2)
	}
	in, out := flag.Arg(0), flag.Arg(1)
	if *quiet {
		o.log = nil
	}
	var err error
	if strings.EqualFold(filepath.Ext(in), ".mdb") {
		err = convertToSQLite(in, out, o)
	} else {
		err = convertToMDB(in, out, o)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "whaa2sqlite:", err)
		os.Exit(1)
	}
}
