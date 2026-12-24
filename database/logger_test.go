package database

import (
	"bytes"
	"strings"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

func TestLoggerHidesQueryValues(t *testing.T) {
	var out bytes.Buffer
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{Logger: newLogger(&out)})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("UPDATE missing_table SET phone = ?", "private-phone").Error; err == nil {
		t.Fatal("query must fail")
	}
	if got := out.String(); !strings.Contains(got, "missing_table") || strings.Contains(got, "private-phone") {
		t.Fatalf("log = %q", got)
	}
}
