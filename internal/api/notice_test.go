package api

import (
	"strings"
	"testing"
)

func TestCleanNotice(t *testing.T) {
	for in, want := range map[string]string{
		"Trial: 90 of 100 used":               "Trial: 90 of 100 used",
		"\x1b[31mred\x1b[0m\r\n\x07 ok\u00e9": "red ok",
		"\x1b[2J\t":                           "",
		strings.Repeat("a", 400):              strings.Repeat("a", 300),
	} {
		if got := cleanNotice(in); got != want {
			t.Errorf("cleanNotice(%q) = %q, want %q", in, got, want)
		}
	}
}
