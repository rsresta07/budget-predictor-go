package main

import "testing"

func TestDatabaseURL(t *testing.T) {
	t.Setenv("DB_HOST", "db.example.com")
	t.Setenv("DB_PORT", "25433")
	t.Setenv("DB_USER", "me")
	t.Setenv("DB_PASSWORD", `a'b\c $%#`)
	t.Setenv("DB_NAME", "my-db")
	t.Setenv("DB_SSLMODE", "")
	got, err := databaseURL()
	want := `host='db.example.com' port='25433' user='me' password='a\'b\\c $%#' dbname='my-db' sslmode='require'`
	if err != nil || got != want {
		t.Fatalf("got %s, %v\nwant %s", got, err, want)
	}
	t.Setenv("DB_HOST", "")
	if _, err := databaseURL(); err == nil {
		t.Error("a missing host must be an error")
	}
}
