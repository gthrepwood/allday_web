#!/bin/sh
# run.sh — run gofmt, vet, test, then start the app
set -e

echo "== gofmt =="
if [ -n "$(gofmt -l .)" ]; then
    echo "gofmt issues found. Run: gofmt -w ."
    gofmt -l .
    exit 1
fi
echo "gofmt clean"

echo "== go vet =="
go vet ./...
echo "vet clean"

echo "== go test =="
go test -count=1 ./...
echo "test clean"

echo "== start app =="
go run .
