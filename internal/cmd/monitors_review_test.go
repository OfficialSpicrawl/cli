package cmd

import (
	"strings"
	"testing"

	"github.com/OfficialSpicrawl/cli/internal/exitcode"
)

const (
	mrEvent  = "0190f600-0000-7000-8000-000000000001"
	mrOther  = "0190f5c4-2b7a-7e10-8d3f-6a1c9e4b2d71"
	mrMULID  = "01J3TW8AVTFR88TFVA3JF4PBBG" // bmM as a ULID, the form the API answers with
	mrLatest = `{"data":[` +
		`{"monitor_id":"` + mrOther + `","event_id":"0190f600-0000-7000-8000-00000000000a","detected_at":"2026-11-25T09:00:00Z","reviewed_at":null},` +
		`{"monitor_id":"` + bmM + `","event_id":"` + mrEvent + `","detected_at":"2026-11-25T08:00:00Z","reviewed_at":null},` +
		`{"monitor_id":"0190f5c4-2b7a-7e10-8d3f-6a1c9e4b2d72","event_id":"0190f600-0000-7000-8000-00000000000c","detected_at":"2026-11-24T08:00:00Z","reviewed_at":"2026-11-24T09:00:00Z"}]}`
	mrReviewed = `{"monitor_id":"` + bmM + `","event_id":"` + mrEvent + `","reviewed_at":"2026-11-25T10:00:00Z"}`
	mrCleared  = `{"monitor_id":"` + bmM + `","event_id":"` + mrEvent + `","reviewed_at":null}`
	mrPath     = "/v1/monitors/" + bmM + "/changes/" + mrEvent + "/review"
)

// mrRun runs the CLI (script mode, --json) against a fake API with routes and
// returns stdout, stderr, the exit code and every request sent.
func mrRun(t *testing.T, routes map[string]pgReply, args ...string) (string, string, int, []recordedRequest) {
	t.Helper()
	partnerStdin(t)
	srv, reqs := pgFake(t, routes)
	out, errb, code := runCLI(t, srv.URL, args...)
	return out, errb, code, recordedSoFar(reqs)
}

func mrHuman(t *testing.T, routes map[string]pgReply, args ...string) (string, string, int, []recordedRequest) {
	t.Helper()
	partnerStdin(t)
	srv, reqs := pgFake(t, routes)
	out, errb, code := runCLIHuman(t, srv.URL, args...)
	return out, errb, code, recordedSoFar(reqs)
}

func TestMonitorReviewExplicitEvent(t *testing.T) {
	for _, c := range []struct {
		name   string
		args   []string
		method string
		reply  string
		want   string
	}{
		{"mark", []string{"monitors", "review", bmM, mrEvent}, "POST", mrReviewed, `"reviewed_at":"2026-11-25T10:00:00Z"`},
		{"undo", []string{"monitors", "review", bmM, mrEvent, "--undo"}, "DELETE", mrCleared, `"reviewed_at":null`},
	} {
		t.Run(c.name, func(t *testing.T) {
			out, _, code, reqs := mrRun(t, map[string]pgReply{c.method + " " + mrPath: {200, c.reply}}, c.args...)
			if code != 0 {
				t.Fatalf("exit %d, out %s", code, out)
			}
			if len(reqs) != 1 {
				t.Fatalf("%d requests, want 1 (no latest-changes lookup with an explicit event)", len(reqs))
			}
			bmWant(t, reqs[0], c.method, mrPath, nil)
			if reqs[0].Query != "" {
				t.Fatalf("query %q, want none", reqs[0].Query)
			}
			if !strings.Contains(bmCompact(out), c.want) || !strings.Contains(out, mrEvent) {
				t.Fatalf("--json must print the answer unchanged, got %s", out)
			}
		})
	}
}

func TestMonitorReviewDefaultsToLatest(t *testing.T) {
	changes := `{"data":[{"id":"` + mrEvent + `","detected_at":"2026-11-25T08:00:00Z","reviewed_at":null}],"next_cursor":"c1"}`
	for _, c := range []struct {
		name, mon string
		undo      bool
	}{
		{"uuid", bmM, false},
		{"ulid", mrMULID, false},
		{"undo", bmM, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			method, reply := "POST", mrReviewed
			args := []string{"monitors", "review", c.mon}
			if c.undo {
				method, reply = "DELETE", mrCleared
				args = append(args, "--undo")
			}
			lookup := "/v1/monitors/" + c.mon + "/changes"
			path := lookup + "/" + mrEvent + "/review"
			out, errb, code, reqs := mrRun(t, map[string]pgReply{
				"GET " + lookup:     {200, changes},
				method + " " + path: {200, reply},
			}, args...)
			if code != 0 {
				t.Fatalf("exit %d, out %s, err %s", code, out, errb)
			}
			if len(reqs) != 2 {
				t.Fatalf("%d requests, want 2", len(reqs))
			}
			bmWant(t, reqs[0], "GET", lookup, nil)
			if reqs[0].Query != "limit=1" {
				t.Fatalf("lookup query %q, want limit=1", reqs[0].Query)
			}
			bmWant(t, reqs[1], method, path, nil)
		})
	}
}

func TestMonitorReviewNoChangeYet(t *testing.T) {
	_, errb, code, reqs := mrRun(t, map[string]pgReply{
		"GET /v1/monitors/" + bmM + "/changes": {200, `{"data":[]}`},
	}, "monitors", "review", bmM)
	if code != exitcode.Usage {
		t.Fatalf("exit %d, want usage (2)", code)
	}
	if !strings.Contains(errb, "monitor "+bmM+" has no change to review yet") {
		t.Fatalf("stderr %s", errb)
	}
	if len(reqs) != 1 || reqs[0].Method != "GET" {
		t.Fatalf("requests %v, want the lookup only (no POST)", reqs)
	}
}

func TestMonitorReviewUnknownMonitor(t *testing.T) {
	partnerStdin(t)
	srv, reqs := newRecordingServer(t, gProblem(404, "ERR::REQUEST::NOT_FOUND", "No such monitor."))
	_, errb, code := runCLI(t, srv.URL, "monitors", "review", bmM)
	if code != exitcode.Request || !strings.Contains(errb, "ERR::REQUEST::NOT_FOUND") {
		t.Fatalf("exit %d, stderr %s", code, errb)
	}
	got := recordedSoFar(reqs)
	if len(got) != 1 || got[0].Method != "GET" || got[0].Path != "/v1/monitors/"+bmM+"/changes" || got[0].Query != "limit=1" {
		t.Fatalf("requests %v, want the single lookup and no POST", got)
	}
}

func TestMonitorReviewLookupFails(t *testing.T) {
	partnerStdin(t)
	srv, reqs := newRecordingServer(t, gProblem(500, "ERR::INTERNAL::DATABASE", "the database is down"))
	_, errb, code := runCLI(t, srv.URL, "monitors", "review", bmM)
	if code != exitcode.Internal {
		t.Fatalf("exit %d, want internal (1)", code)
	}
	if !strings.Contains(errb, "ERR::INTERNAL::DATABASE") {
		t.Fatalf("the API error must surface: %s", errb)
	}
	if got := recordedSoFar(reqs); len(got) != 1 || got[0].Method != "GET" {
		t.Fatalf("requests %v, want the lookup only", got)
	}
}

func TestMonitorReviewProblems(t *testing.T) {
	for _, c := range []struct {
		status int
		code   string
		exit   int
	}{
		{404, "ERR::REQUEST::NOT_FOUND", exitcode.Request},
		{400, "ERR::REQUEST::INVALID_PARAMETER", exitcode.Request},
		{401, "ERR::AUTH::INVALID_KEY", exitcode.Auth},
	} {
		for _, undo := range []bool{false, true} {
			method := "POST"
			args := []string{"monitors", "review", bmM, mrEvent}
			if undo {
				method = "DELETE"
				args = append(args, "--undo")
			}
			t.Run(method+" "+c.code, func(t *testing.T) {
				partnerStdin(t)
				srv, reqs := newRecordingServer(t, gProblem(c.status, c.code, "nope"))
				out, errb, code := runCLI(t, srv.URL, args...)
				if code != c.exit {
					t.Fatalf("exit %d, want %d", code, c.exit)
				}
				if !strings.Contains(errb, c.code) {
					t.Fatalf("stderr must name %s: %s", c.code, errb)
				}
				if strings.Contains(out, "reviewed") {
					t.Fatalf("no success line on failure: %s", out)
				}
				if got := recordedSoFar(reqs); len(got) != 1 || got[0].Method != method {
					t.Fatalf("requests %v, want one %s", got, method)
				}
			})
		}
	}
}

func TestMonitorReviewHuman(t *testing.T) {
	out, _, code, _ := mrHuman(t, map[string]pgReply{"POST " + mrPath: {200, mrReviewed}}, "monitors", "review", bmM, mrEvent)
	if code != 0 || !strings.Contains(out, "Marked change "+mrEvent+" reviewed (2026-11-25T10:00:00Z)") {
		t.Fatalf("exit %d, out %s", code, out)
	}
	out, _, code, _ = mrHuman(t, map[string]pgReply{"DELETE " + mrPath: {200, mrCleared}}, "monitors", "review", bmM, mrEvent, "--undo")
	if code != 0 || !strings.Contains(out, "Cleared the review of change "+mrEvent) {
		t.Fatalf("exit %d, out %s", code, out)
	}
}

func TestMonitorsLatest(t *testing.T) {
	for _, c := range []struct {
		args  []string
		query string
	}{
		{[]string{"monitors", "latest"}, ""},
		{[]string{"monitors", "latest", "--unreviewed"}, "reviewed=false"},
	} {
		out, _, code, reqs := mrRun(t, map[string]pgReply{"GET /v1/monitors/latest-changes": {200, mrLatest}}, c.args...)
		if code != 0 {
			t.Fatalf("%v: exit %d", c.args, code)
		}
		if len(reqs) != 1 {
			t.Fatalf("%v: %d requests", c.args, len(reqs))
		}
		bmWant(t, reqs[0], "GET", "/v1/monitors/latest-changes", nil)
		if reqs[0].Query != c.query {
			t.Fatalf("%v: query %q, want %q", c.args, reqs[0].Query, c.query)
		}
		if bmCompact(out) != bmCompact(mrLatest) {
			t.Fatalf("--json must print the answer unchanged, got %s", out)
		}
	}
}

func TestMonitorsLatestHuman(t *testing.T) {
	out, _, code, _ := mrHuman(t, map[string]pgReply{"GET /v1/monitors/latest-changes": {200, mrLatest}}, "monitors", "latest")
	if code != 0 {
		t.Fatalf("exit %d", code)
	}
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if len(lines) != 4 || strings.Join(strings.Fields(lines[0]), " ") != "MONITOR EVENT DETECTED REVIEWED" {
		t.Fatalf("table:\n%s", out)
	}
	if f := strings.Fields(lines[2]); len(f) != 4 || f[0] != bmM || f[1] != mrEvent || f[3] != "—" {
		t.Fatalf("unreviewed row %q", lines[2])
	}
	if f := strings.Fields(lines[3]); len(f) != 4 || f[3] != "2026-11-24T09:00:00Z" {
		t.Fatalf("reviewed row %q", lines[3])
	}

	for _, c := range []struct {
		args []string
		msg  string
	}{
		{[]string{"monitors", "latest"}, "no changes yet"},
		{[]string{"monitors", "latest", "--unreviewed"}, "nothing to review"},
	} {
		out, errb, code, _ := mrHuman(t, map[string]pgReply{"GET /v1/monitors/latest-changes": {200, `{"data":[]}`}}, c.args...)
		if code != 0 || out != "" || !strings.Contains(errb, c.msg) {
			t.Fatalf("%v: exit %d, stdout %q, stderr %q; want %q on stderr", c.args, code, out, errb, c.msg)
		}
	}
}

func TestMonitorsLatestFails(t *testing.T) {
	partnerStdin(t)
	srv, _ := newRecordingServer(t, gProblem(400, "ERR::REQUEST::INVALID_PARAMETER", "`reviewed` must be true or false."))
	_, errb, code := runCLI(t, srv.URL, "monitors", "latest", "--unreviewed")
	if code != exitcode.Request || !strings.Contains(errb, "ERR::REQUEST::INVALID_PARAMETER") {
		t.Fatalf("exit %d, stderr %s", code, errb)
	}
}

func TestMonitorsChangesReviewedColumn(t *testing.T) {
	changes := `{"data":[` +
		`{"id":"` + mrEvent + `","detected_at":"2026-11-25T08:00:00Z","diff":"+a\n","summary":null,"notified_at":null,"reviewed_at":"2026-11-25T10:00:00Z"},` +
		`{"id":"0190f600-0000-7000-8000-000000000002","detected_at":"2026-11-24T08:00:00Z","diff":"+b\n","summary":null,"notified_at":null,"reviewed_at":null}]}`
	out, _, code, _ := mrHuman(t, map[string]pgReply{"GET /v1/monitors/" + bmM + "/changes": {200, changes}}, "monitors", "changes", bmM)
	if code != 0 {
		t.Fatalf("exit %d", code)
	}
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if len(lines) != 3 || !strings.HasSuffix(strings.TrimSpace(lines[0]), "REVIEWED") {
		t.Fatalf("table:\n%s", out)
	}
	if !strings.HasSuffix(strings.TrimSpace(lines[1]), "2026-11-25T10:00:00Z") || !strings.HasSuffix(strings.TrimSpace(lines[2]), "—") {
		t.Fatalf("REVIEWED cells:\n%s", out)
	}
}

func TestMonitorReviewUsageErrors(t *testing.T) {
	partnerStdin(t)
	for _, args := range [][]string{
		{"monitors", "review"},
		{"monitors", "review", bmM, mrEvent, "extra"},
		{"monitors", "latest", "extra"},
		{"monitors", "latest", "--unreviewed=maybe"},
	} {
		srv, reqs := pgFake(t, nil)
		_, _, code := runCLI(t, srv.URL, args...)
		if code != exitcode.Usage || len(recordedSoFar(reqs)) != 0 {
			t.Errorf("%v: exit %d with %d calls, want usage (2) and none", args, code, len(recordedSoFar(reqs)))
		}
	}
}
