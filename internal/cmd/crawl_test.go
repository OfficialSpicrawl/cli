package cmd

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/OfficialSpicrawl/cli/internal/exitcode"
)

const crID = "0190f5c4-2b7a-7e10-8d3f-6a1c9e4b2d70"

// crRun runs the CLI without --json, the way a script that pipes stdout does.
func crRun(t *testing.T, baseURL string, args ...string) (string, string, int) {
	t.Helper()
	return crRunAs(t, false, baseURL, args...)
}

// crHuman runs the CLI the way a person at a terminal sees it.
func crHuman(t *testing.T, baseURL string, args ...string) (string, string, int) {
	t.Helper()
	return crRunAs(t, true, baseURL, args...)
}

func crRunAs(t *testing.T, human bool, baseURL string, args ...string) (string, string, int) {
	t.Helper()
	t.Setenv("SPICRAWL_CONFIG", t.TempDir()+"/config.json")
	t.Setenv("SPICRAWL_API_KEY", testKey)
	var out, errb bytes.Buffer
	stdout, stderr, humanOutput = &out, &errb, human
	defer func() {
		stdout, stderr, humanOutput = os.Stdout, os.Stderr, false
		resetFlags(rootCmd)
	}()
	rootCmd.SetArgs(append([]string{"--base-url", baseURL}, args...))
	code := Execute()
	return out.String(), errb.String(), code
}

func crFake(t *testing.T, routes map[string]pgReply) (string, *[]recordedRequest) {
	srv, reqs := pgFake(t, routes)
	return srv.URL, reqs
}

func TestMapPrintsOneURLPerLine(t *testing.T) {
	base, reqs := crFake(t, map[string]pgReply{"POST /v1/map": {200, crMap}})
	out, errOut, code := crRun(t, base, "map", "https://docs.example.com",
		"--limit", "50", "--include", "/docs/*", "--include", "/blog/*", "--exclude", "/docs/old/*",
		"--sitemap", "only", "--subdomains", "--render")
	if code != 0 {
		t.Fatalf("exit %d %s", code, errOut)
	}
	if out != "https://docs.example.com/\nhttps://docs.example.com/docs/intro\n" {
		t.Fatalf("stdout %q, want the bare URLs, one per line, even when piped", out)
	}
	for _, want := range []string{"more URLs matched", "sitemap", "3 credits"} {
		if !strings.Contains(errOut, want) {
			t.Fatalf("stderr %q lacks %q", errOut, want)
		}
	}
	bmWant(t, recordedSoFar(reqs)[0], "POST", "/v1/map", map[string]any{
		"url": "https://docs.example.com", "limit": float64(50), "include_paths": []string{"/docs/*", "/blog/*"},
		"exclude_paths": []string{"/docs/old/*"}, "sitemap": "only", "allow_subdomains": true, "js_render": true})
}

func TestMapSendsOnlyTheURLByDefault(t *testing.T) {
	base, reqs := crFake(t, map[string]pgReply{"POST /v1/map": {200, crMap}})
	crRun(t, base, "map", "https://docs.example.com")
	bmWant(t, recordedSoFar(reqs)[0], "POST", "/v1/map", map[string]any{"url": "https://docs.example.com"})
}

func TestMapJSONIsTheAnswerUnchanged(t *testing.T) {
	base, _ := crFake(t, map[string]pgReply{"POST /v1/map": {200, crMap}})
	out, _, code := crRun(t, base, "--json", "map", "https://docs.example.com")
	if code != 0 || !strings.Contains(bmCompact(out), `"credits_charged":3`) || !strings.Contains(out, `"lastmod": "2026-11-01"`) {
		t.Fatalf("exit %d: %s", code, out)
	}
}

func TestCrawlStartRequest(t *testing.T) {
	base, reqs := crFake(t, map[string]pgReply{"POST /v1/crawl": {202, crCreated}})
	out, errOut, code := crRun(t, base, "--json", "crawl", "start", "https://docs.example.com",
		"--limit", "200", "--max-depth", "2", "--include", "/docs/*", "--exclude", "/docs/old/*", "--subdomains",
		"--sitemap", "skip", "--ignore-query", "--max-credits", "500",
		"--format", "html", "--main-content", "--render", "--mode", "auto", "--wait-for", "#app", "--wait-for-timeout", "3000")
	if code != 0 {
		t.Fatalf("exit %d %s", code, errOut)
	}
	if !strings.Contains(bmCompact(out), `"estimate_credits":200`) {
		t.Fatalf("--json must print the answer unchanged, got %s", out)
	}
	r := recordedSoFar(reqs)[0]
	if r.Method != "POST" || r.Path != "/v1/crawl" {
		t.Fatalf("%s %s", r.Method, r.Path)
	}
	got := pgJSONBody(t, r)
	opts, _ := got["scrape_options"].(map[string]any)
	delete(got, "scrape_options")
	wantTop := `{"allow_subdomains":true,"exclude_paths":["/docs/old/*"],"ignore_query_params":true,"include_paths":["/docs/*"],"limit":200,"max_credits":500,"max_depth":2,"sitemap":"skip","url":"https://docs.example.com"}`
	wantOpts := `{"js_render":true,"main_content_only":true,"mode":"auto","response_format":"html","timeout":3000,"wait_for":"#app"}`
	for what, pair := range map[string][2]any{"body": {got, wantTop}, "scrape_options": {opts, wantOpts}} {
		b, _ := json.Marshal(pair[0])
		if string(b) != pair[1] {
			t.Fatalf("%s = %s, want %s", what, b, pair[1])
		}
	}
}

func TestCrawlStartDefaultsSendOnlyURLAndLimit(t *testing.T) {
	base, reqs := crFake(t, map[string]pgReply{"POST /v1/crawl": {202, crCreated}})
	crRun(t, base, "crawl", "start", "https://docs.example.com", "--limit", "10")
	bmWant(t, recordedSoFar(reqs)[0], "POST", "/v1/crawl", map[string]any{"url": "https://docs.example.com", "limit": float64(10)})
}

func TestCrawlStartLinksAndExtract(t *testing.T) {
	opts := func(args ...string) map[string]any {
		base, reqs := crFake(t, map[string]pgReply{"POST /v1/crawl": {202, crCreated}})
		_, errOut, code := crRun(t, base, append([]string{"--json", "crawl", "start", "https://docs.example.com", "--limit", "5"}, args...)...)
		if code != 0 {
			t.Fatalf("exit %d %s", code, errOut)
		}
		o, _ := pgJSONBody(t, recordedSoFar(reqs)[0])["scrape_options"].(map[string]any)
		return o
	}
	for name, c := range map[string]struct {
		args []string
		want string
	}{
		"links":  {[]string{"--links", "--format", "json"}, `{"links":true,"response_format":"json"}`},
		"prompt": {[]string{"--ai", "the title"}, `{"ai_extract":{"prompt":"the title"}}`},
		"schema": {[]string{"--ai-schema", `{"type":"object"}`}, `{"ai_extract":{"schema":{"type":"object"}}}`},
	} {
		b, _ := json.Marshal(opts(c.args...))
		if string(b) != c.want {
			t.Fatalf("%s: scrape_options = %s, want %s", name, b, c.want)
		}
	}
}

func TestCrawlStartAIFlagsAreExclusive(t *testing.T) {
	base, reqs := crFake(t, map[string]pgReply{"POST /v1/crawl": {202, crCreated}})
	_, _, code := crRun(t, base, "crawl", "start", "https://docs.example.com", "--limit", "5", "--ai", "x", "--ai-schema", "{}")
	if code == 0 || len(recordedSoFar(reqs)) != 0 {
		t.Fatalf("want a usage error and no request, got exit %d with %d requests", code, len(recordedSoFar(reqs)))
	}
}

func TestCrawlStartNeedsLimitAndSendsNothing(t *testing.T) {
	base, reqs := crFake(t, nil)
	_, errOut, code := crRun(t, base, "crawl", "start", "https://docs.example.com")
	if code != exitcode.Usage || !strings.Contains(errOut, "--limit is required") || len(recordedSoFar(reqs)) != 0 {
		t.Fatalf("exit %d, %d requests, stderr %s", code, len(recordedSoFar(reqs)), errOut)
	}
}

func TestCrawlErrorsMapToExitCodes(t *testing.T) {
	problem := func(status int, code string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) { writeProblem(w, status, code, false) }
	}
	srv, _ := newRecordingServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/map":
			problem(400, "ERR::REQUEST::INVALID_PARAMETER")(w, r)
		case "/v1/crawl":
			problem(402, "ERR::LIMIT::QUOTA_EXCEEDED")(w, r)
		case "/v1/crawl/" + crID, "/v1/crawl/" + crID + "/pages":
			problem(404, "ERR::REQUEST::NOT_FOUND")(w, r)
		case "/v1/crawl/" + crID + "/cancel":
			problem(409, "ERR::REQUEST::CONFLICT")(w, r)
		}
	})
	cases := []struct {
		name string
		args []string
		code int
	}{
		{"map 400", []string{"map", "https://x.example", "--sitemap", "bogus"}, exitcode.Request},
		{"start 402", []string{"crawl", "start", "https://x.example", "--limit", "5"}, exitcode.Limit},
		{"status 404", []string{"crawl", "status", crID}, exitcode.Request},
		{"pages 404", []string{"crawl", "pages", crID}, exitcode.Request},
		{"cancel 409", []string{"crawl", "cancel", crID, "--yes"}, exitcode.Request},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, errOut, code := crRun(t, srv.URL, append([]string{"--json"}, c.args...)...)
			if code != c.code {
				t.Fatalf("exit %d, want %d (%s)", code, c.code, errOut)
			}
			var doc map[string]any
			if err := json.Unmarshal([]byte(errOut), &doc); err != nil || doc["code"] == nil {
				t.Fatalf("stderr is not the problem document: %q", errOut)
			}
		})
	}
	// 409 on start (a third running crawl) is ERR::REQUEST::CONFLICT, like a cancel of a finished crawl: exit 4.
	busy, _ := newRecordingServer(t, func(w http.ResponseWriter, _ *http.Request) { writeProblem(w, 409, "ERR::REQUEST::CONFLICT", false) })
	if _, _, code := crRun(t, busy.URL, "crawl", "start", "https://x.example", "--limit", "5"); code != exitcode.Request {
		t.Fatalf("start 409 exit %d, want %d", code, exitcode.Request)
	}
}

func TestCrawlPagesPagination(t *testing.T) {
	var calls atomic.Int32
	srv, reqs := newRecordingServer(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Query().Get("cursor") {
		case "":
			fmt.Fprint(w, `{"data":[{"url":"https://e.example/1","depth":0,"status":"done","content":"one"}],"next_cursor":"c2"}`)
		case "c2":
			fmt.Fprint(w, `{"data":[{"url":"https://e.example/2","depth":1,"status":"done","content":"two"}],"next_cursor":"c3"}`)
		default:
			fmt.Fprint(w, `{"data":[{"url":"https://e.example/3","depth":1,"status":"done","content":"three"}],"next_cursor":null}`)
		}
	})

	// One page by default, with its cursor, unchanged.
	out, _, code := crRun(t, srv.URL, "--json", "crawl", "pages", crID, "--status", "done", "--limit", "1")
	if code != 0 || !strings.Contains(bmCompact(out), `"next_cursor":"c2"`) || strings.Contains(out, "two") {
		t.Fatalf("exit %d: %s", code, out)
	}
	first := recordedSoFar(reqs)[0]
	if first.Path != "/v1/crawl/"+crID+"/pages" || first.Query != "limit=1&status=done" {
		t.Fatalf("request %s?%s", first.Path, first.Query)
	}

	// --all follows next_cursor to the end and merges the pages.
	calls.Store(0)
	out, _, code = crRun(t, srv.URL, "--json", "crawl", "pages", crID, "--all")
	var merged struct {
		Data []struct{ Content string } `json:"data"`
	}
	if err := json.Unmarshal([]byte(out), &merged); err != nil || code != 0 {
		t.Fatalf("exit %d: %v: %s", code, err, out)
	}
	if calls.Load() != 3 || len(merged.Data) != 3 || merged.Data[2].Content != "three" {
		t.Fatalf("%d calls, %+v", calls.Load(), merged.Data)
	}
	if strings.Contains(out, "next_cursor") {
		t.Fatalf("a merged answer has no cursor: %s", out)
	}

	// --cursor resumes.
	crRun(t, srv.URL, "--json", "crawl", "pages", crID, "--cursor", "c3")
	got := recordedSoFar(reqs)
	if q := got[len(got)-1].Query; q != "cursor=c3" {
		t.Fatalf("resumed with %q", q)
	}
}

func TestCrawlPagesHumanHidesContentAndHintsCursor(t *testing.T) {
	base, _ := crFake(t, map[string]pgReply{"GET /v1/crawl/" + crID + "/pages": {200, crPages}})
	out, errOut, code := crHuman(t, base, "crawl", "pages", crID)
	if code != 0 || strings.Contains(out, "# Intro") || !strings.Contains(out, "failed (target returned 404)") {
		t.Fatalf("exit %d: %s", code, out)
	}
	if !strings.Contains(errOut, "more pages: --cursor eyJpZCI6MTAwfQ, or --all") {
		t.Fatalf("stderr %q", errOut)
	}
}

func TestCrawlStatusWaitPollsUntilCompleted(t *testing.T) {
	var n atomic.Int32
	srv, reqs := newRecordingServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if n.Add(1) < 3 {
			fmt.Fprint(w, crRunning)
			return
		}
		fmt.Fprint(w, strings.Replace(crRunning, `"status":"running"`, `"status":"completed"`, 1))
	})
	out, errOut, code := crRun(t, srv.URL, "--json", "crawl", "status", crID, "--wait", "--poll", "1ms")
	if code != 0 || len(recordedSoFar(reqs)) != 3 || !strings.Contains(bmCompact(out), `"status":"completed"`) {
		t.Fatalf("exit %d, %d polls: %s %s", code, len(recordedSoFar(reqs)), out, errOut)
	}
}

func TestCrawlStartWaitFollowsAndFailedExits4(t *testing.T) {
	srv, reqs := newRecordingServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == "POST" {
			w.WriteHeader(202)
			fmt.Fprint(w, crCreated)
			return
		}
		fmt.Fprint(w, crFailed)
	})
	out, errOut, code := crRun(t, srv.URL, "crawl", "start", "https://example.com", "--limit", "5", "--wait", "--poll", "1ms")
	if code != exitcode.Request {
		t.Fatalf("exit %d, want 4: %s", code, errOut)
	}
	if !strings.Contains(out, "failed") || !strings.Contains(errOut, "robots.txt unreachable") || len(recordedSoFar(reqs)) != 2 {
		t.Fatalf("stdout %q stderr %q", out, errOut)
	}
}

func TestCrawlWaitGivesUpWithExit11(t *testing.T) {
	base, _ := crFake(t, map[string]pgReply{"GET /v1/crawl/" + crID: {200, crRunning}})
	out, errOut, code := crRun(t, base, "crawl", "status", crID, "--wait", "--poll", "5ms", "--max-wait", "30ms")
	if code != exitcode.Pending || !strings.Contains(errOut, "spicrawl crawl status "+crID+" --wait") || !strings.Contains(out, "running") {
		t.Fatalf("exit %d: %s | %s", code, out, errOut)
	}
}

func TestCrawlWaitRetriesATransientFailure(t *testing.T) {
	var n atomic.Int32
	srv, _ := newRecordingServer(t, func(w http.ResponseWriter, r *http.Request) {
		if n.Add(1) == 1 {
			writeProblem(w, 502, "ERR::INTERNAL::UPSTREAM", true)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, strings.Replace(crRunning, `"status":"running"`, `"status":"completed"`, 1))
	})
	_, errOut, code := crRun(t, srv.URL, "crawl", "status", crID, "--wait", "--poll", "1ms")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
}

func TestCrawlCancel(t *testing.T) {
	base, reqs := crFake(t, map[string]pgReply{"POST /v1/crawl/" + crID + "/cancel": {200, crRunning}})
	_, errOut, code := crRun(t, base, "crawl", "cancel", crID)
	if code != exitcode.Usage || !strings.Contains(errOut, "pass --yes") || len(recordedSoFar(reqs)) != 0 {
		t.Fatalf("without a terminal and without --yes: exit %d, %d requests, %s", code, len(recordedSoFar(reqs)), errOut)
	}
	_, _, code = crRun(t, base, "crawl", "cancel", crID, "--yes")
	if code != 0 || len(recordedSoFar(reqs)) != 1 {
		t.Fatalf("exit %d, %d requests", code, len(recordedSoFar(reqs)))
	}
}

func TestCrawlListHuman(t *testing.T) {
	base, _ := crFake(t, map[string]pgReply{"GET /v1/crawl": {200, crList}})
	out, _, code := crHuman(t, base, "crawl", "list")
	if code != 0 || !strings.Contains(out, "38/120") || !strings.Contains(out, "failed") {
		t.Fatalf("exit %d: %s", code, out)
	}
}
