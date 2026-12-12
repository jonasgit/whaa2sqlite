@echo off
rem Builds whaa2sqlite.exe. It must be 32-bit: only the 32-bit Access ODBC
rem driver opens HEMAKTIE.MDB.
rem   make         build whaa2sqlite.exe
rem   make test    run the tests
rem   make clean   delete whaa2sqlite.exe
setlocal
set GOOS=windows
set GOARCH=386
set CGO_ENABLED=0

if "%~1"=="" goto build
if /i "%~1"=="build" goto build
if /i "%~1"=="test" goto test
if /i "%~1"=="clean" goto clean
echo usage: make [build^|test^|clean]
exit /b 2

:build
go build -trimpath -o whaa2sqlite.exe . || exit /b 1
echo built whaa2sqlite.exe
exit /b 0

:test
go test ./... || exit /b 1
exit /b 0

:clean
if exist whaa2sqlite.exe del whaa2sqlite.exe
exit /b 0
