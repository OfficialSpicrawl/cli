package cmd

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/OfficialSpicrawl/cli/internal/ui"
)

const testNotice = "Trial: 90 of 100 credits used. Add a plan: https://example.com/billing"

func TestAccountNotice(t *testing.T) {
	line := "Spicrawl account notice: " + testNotice + "\n"
	ok := `{"data":[],"content":"page"}`
	problem := `{"code":"ERR::LIMIT::QUOTA_EXCEEDED","status":402,"detail":"no credits left"}`

	for _, c := range []struct {
		name     string
		args     []string
		notice   string
		status   int
		json     bool // JSON output, as when stdout is piped
		terminal bool // stderr is a terminal
		want     int
	}{
		{name: "shown once over several calls", args: []string{"status"}, notice: testNotice, status: 200, want: 1},
		{name: "on an error", args: []string{"scrape", "https://example.com"}, notice: testNotice, status: 402, want: 1},
		{name: "absent header", args: []string{"scrape", "https://example.com"}, status: 200},
		{name: "--quiet", args: []string{"-q", "scrape", "https://example.com"}, notice: testNotice, status: 200},
		{name: "--json", args: []string{"--json", "scrape", "https://example.com"}, notice: testNotice, status: 200, terminal: true},
		{name: "piped stdout, stderr captured", args: []string{"scrape", "https://example.com"}, notice: testNotice, status: 200, json: true},
		{name: "piped stdout, stderr a terminal", args: []string{"scrape", "https://example.com"}, notice: testNotice, status: 200, json: true, terminal: true, want: 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if c.notice != "" {
					w.Header().Set("X-Spicrawl-Notice", c.notice)
				}
				if c.status >= 400 {
					w.Header().Set("Content-Type", "application/problem+json")
					w.WriteHeader(c.status)
					_, _ = io.WriteString(w, problem)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, ok)
			}))
			defer srv.Close()
			t.Setenv("SPICRAWL_CONFIG", t.TempDir()+"/config.json")
			t.Setenv("SPICRAWL_API_KEY", testKey)

			var out, errb bytes.Buffer
			stdout, stderr, humanOutput = &out, &errb, !c.json
			if c.terminal {
				liveTerm = ui.Force(&errb)
			}
			defer func() {
				stdout, stderr, humanOutput, liveTerm = os.Stdout, os.Stderr, false, nil
				resetFlags(rootCmd)
			}()
			rootCmd.SetArgs(append([]string{"--base-url", srv.URL}, c.args...))
			Execute()

			if n := strings.Count(errb.String(), line); n != c.want {
				t.Errorf("notice on stderr %d times, want %d\nstderr: %q", n, c.want, errb.String())
			}
			if strings.Contains(out.String(), testNotice) {
				t.Errorf("notice on stdout: %q", out.String())
			}
		})
	}
}
