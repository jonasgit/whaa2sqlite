#!/bin/sh
# Builds whaa2sqlite.exe for Windows from Linux or macOS. It must be 32-bit:
# only the 32-bit Access ODBC driver opens HEMAKTIE.MDB.
#   ./make.sh         build whaa2sqlite.exe
#   ./make.sh test    run the tests (natively; the MDB side needs Windows)
#   ./make.sh clean   delete whaa2sqlite.exe
set -e
cd "$(dirname "$0")"

case "${1:-build}" in
build)
	GOOS=windows GOARCH=386 CGO_ENABLED=0 go build -trimpath -o whaa2sqlite.exe .
	echo "built whaa2sqlite.exe"
	;;
test)
	go test ./...
	;;
clean)
	rm -f whaa2sqlite.exe
	;;
*)
	echo "usage: ./make.sh [build|test|clean]" >&2
	exit 2
	;;
esac
