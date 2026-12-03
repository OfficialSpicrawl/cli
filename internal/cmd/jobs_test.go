package cmd

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/OfficialSpicrawl/cli/internal/exitcode"
)

// Request bodies are asserted with bmWant (brand_monitors_test.go): every key
// sent, and nothing else.

const (
	jobA = `{"id":"gh_1","platform":"greenhouse","title":"Product Designer","company":"Acme","url":"https://boards.example.com/acme/1",` +
		`"apply_url":"https://boards.example.com/acme/1/apply","location":"Berlin","workplace":"remote","posted_at":"2026-11-30T10:00:00Z","status":"open","people":[]}`
	jobB = `{"id":"lv_2","platform":"lever","title":"UX Researcher","company":"Globex","url":"https://jobs.example.com/globex/2",` +
		`"apply_url":"https://jobs.example.com/globex/2","location":"","workplace":null,"posted_at":null,"status":"open"}`
	jobC = `{"id":"ab_3","platform":"ashby","title":"Design Lead","company":"Initech","url":"https://jobs.example.com/initech/3",` +
		`"apply_url":"https://jobs.example.com/initech/3","location":"Remote","workplace":"remote","posted_at":"2026-11-29T08:00:00Z","status":"open"}`

	jobsDaily = "ERR::LIMIT::DAILY_LIMIT_EXCEEDED"
)

// jobsReply is one answer of the fake API: a JSON body, or (code set) a problem.
type jobsReply struct {
	status    int
	body      string
	code      string
	retryable bool
}

func jobsOK(body string) jobsReply { return jobsReply{status: 200, body: body} }

// jobsFake answers POST /v1/jobs/search by the request's cursor ("" for the
// first page) and records every request. A cursor it has no answer for fails
// the test.
func jobsFake(t *testing.T, byCursor map[string]jobsReply) (*httptest.Server, *[]recordedRequest) {
	t.Helper()
	var reqs []recordedRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		recordedMu.Lock()
		reqs = append(reqs, recordedRequest{r.Method, r.URL.Path, r.URL.RawQuery, r.Header.Clone(), b})
		recordedMu.Unlock()
		if r.Method != http.MethodPost || r.URL.Path != "/v1/jobs/search" {
			writeProblem(w, http.StatusNotFound, "ERR::REQUEST::NOT_FOUND", false)
			return
		}
		var in struct {
			Cursor string `json:"cursor"`
		}
		_ = json.Unmarshal(b, &in)
		rep, ok := byCursor[in.Cursor]
		if !ok {
			t.Errorf("unexpected cursor %q", in.Cursor)
			writeProblem(w, http.StatusNotFound, "ERR::REQUEST::NOT_FOUND", false)
			return
		}
		if rep.code != "" {
			writeProblem(w, rep.status, rep.code, rep.retryable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(rep.status)
		_, _ = io.WriteString(w, rep.body)
	}))
	t.Cleanup(srv.Close)
	return srv, &reqs
}

func jobsPageBody(next string, credits int, jobs ...string) string {
	s := `{"jobs":[` + strings.Join(jobs, ",") + `]`
	if next != "" {
		s += `,"next_cursor":"` + next + `"`
	}
	return s + `,"credits_used":` + itoa(credits) + `}`
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

// jobsOnePage runs the command against one page that has no more results and
// returns the single request it sent.
func jobsOnePage(t *testing.T, args ...string) recordedRequest {
	t.Helper()
	srv, reqs := jobsFake(t, map[string]jobsReply{"": jobsOK(jobsPageBody("", 2, jobA)), "abc": jobsOK(jobsPageBody("", 2, jobA))})
	_, errb, code := runCLI(t, srv.URL, append([]string{"jobs", "search"}, args...)...)
	if code != 0 {
		t.Fatalf("%v: exit %d: %s", args, code, errb)
	}
	got := recordedSoFar(reqs)
	if len(got) != 1 {
		t.Fatalf("%v: %d requests, want 1", args, len(got))
	}
	return got[0]
}

func jobsCompact(t *testing.T, s string) string {
	t.Helper()
	var b bytes.Buffer
	if err := json.Compact(&b, []byte(s)); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, s)
	}
	return b.String()
}

func jobsDecode(t *testing.T, s string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, s)
	}
	return m
}

// jobsRow splits a plain table line into its cells (tabwriter pads with 2+ spaces).
var jobsCells = regexp.MustCompile(`\s{2,}`)

func jobsRow(line string) []string { return jobsCells.Split(strings.TrimSpace(line), -1) }

func TestJobsSearchBodyIsExactlyTheFlagsSet(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want map[string]any
	}{
		{"positional title", []string{"ux designer"}, map[string]any{"title": "ux designer"}},
		{"--title", []string{"--title", "ux designer"}, map[string]any{"title": "ux designer"}},
		{"blank title is left out", []string{"   ", "--region", "Germany"}, map[string]any{"region": "Germany"}},
		{"--remote", []string{"designer", "--remote"}, map[string]any{"title": "designer", "workplace": []string{"remote"}}},
		{"--remote with --workplace remote once", []string{"--workplace", "remote", "--remote"}, map[string]any{"workplace": []string{"remote"}}},
		{"--remote adds to --workplace", []string{"--workplace", "hybrid", "--remote"}, map[string]any{"workplace": []string{"hybrid", "remote"}}},
		{"visa false is sent", []string{"--visa-sponsorship=false", "--region", "DE"}, map[string]any{"visa_sponsorship": false, "region": "DE"}},
		{"limit bounds", []string{"x", "--limit", "1"}, map[string]any{"title": "x", "limit": float64(1)}},
		{"limit 50", []string{"x", "--limit", "50"}, map[string]any{"title": "x", "limit": float64(50)}},
		{"find contacts limit 10", []string{"x", "--find-contacts", "--limit", "10"}, map[string]any{"title": "x", "find_contacts": true, "limit": float64(10)}},
		{"salary", []string{"x", "--salary-min", "80000", "--salary-currency", " eur "}, map[string]any{"title": "x", "salary_min": float64(80000), "salary_currency": "EUR"}},
		{"salary without currency", []string{"x", "--salary-min", "50000.5"}, map[string]any{"title": "x", "salary_min": 50000.5}},
		{"every flag", []string{"ux designer",
			"--company", "Stripe", "--posting-id", "gh_1", "--posted-within", "7d", "--first-seen-within", "3d",
			"--region", "Germany", "--country", "DE", "--workplace", "hybrid", "--visa-sponsorship",
			"--platform", "greenhouse", "--seniority", "senior", "--employment-type", "full_time", "--skill", "go",
			"--language", "en", "--salary-min", "80000", "--salary-currency", "eur", "--status", "any",
			"--include-description", "--find-contacts", "--limit", "10", "--cursor", "abc"},
			map[string]any{"title": "ux designer", "companies": []string{"Stripe"}, "posting_id": "gh_1", "posted_within": "7d",
				"first_seen_within": "3d", "region": "Germany", "country": "DE", "workplace": []string{"hybrid"}, "visa_sponsorship": true,
				"platforms": []string{"greenhouse"}, "seniority": []string{"senior"}, "employment_type": []string{"full_time"},
				"skills": []string{"go"}, "language": "en", "salary_min": float64(80000), "salary_currency": "EUR", "status": "any",
				"include_description": true, "find_contacts": true, "limit": float64(10), "cursor": "abc"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := jobsOnePage(t, c.args...)
			bmWant(t, r, "POST", "/v1/jobs/search", c.want)
		})
	}
}

func TestJobsSearchListsMergeLowercaseAndDeduplicate(t *testing.T) {
	r := jobsOnePage(t, "--workplace", "Remote,HYBRID", "--workplace", "remote", "--remote",
		"--platform", "Greenhouse,lever", "--platform", "LEVER",
		"--seniority", "Senior,lead", "--seniority", "senior",
		"--employment-type", "FULL_TIME,contract", "--employment-type", "contract",
		"--status", "ANY",
		"--company", "Stripe", "--company", "Notion", "--company", "Linear",
		"--skill", "go,postgresql", "--skill", "kubernetes")
	bmWant(t, r, "POST", "/v1/jobs/search", map[string]any{
		"workplace":       []string{"remote", "hybrid"},
		"platforms":       []string{"greenhouse", "lever"},
		"seniority":       []string{"senior", "lead"},
		"employment_type": []string{"full_time", "contract"},
		"status":          "any",
		"companies":       []string{"Stripe", "Notion", "Linear"},
		"skills":          []string{"go", "postgresql", "kubernetes"},
	})
}

// Company names and skills are not enums, but a repeated one is still one filter.
// Each counts toward the API's caps (25 companies, 10 skills).
func TestJobsSearchCompanyAndSkillRepeatsDeduplicate(t *testing.T) {
	r := jobsOnePage(t, "--company", "Stripe", "--company", "Notion", "--company", "stripe", "--company", " notion ", "--skill", "go,go", "--skill", "go")
	bmWant(t, r, "POST", "/v1/jobs/search", map[string]any{
		"companies": []string{"Stripe", "Notion"},
		"skills":    []string{"go"},
	})
}

func TestJobsSearchUsageErrorsSendNothing(t *testing.T) {
	partnerStdin(t)
	for _, args := range [][]string{
		{"ux", "--title", "ux"},
		{"ux", "designer"},
		{"--workplace", "moon"},
		{"--workplace", "remote,office"},
		{"x", "--platform", "linkedin"},
		{"x", "--seniority", "boss"},
		{"x", "--employment-type", "gig"},
		{"x", "--status", "open-ish"},
		{"x", "--salary-currency", "EUR"},
		{"x", "--salary-min", "0"},
		{"x", "--salary-min", "-5"},
		{"x", "--limit", "0"},
		{"x", "--limit", "51"},
		{"x", "--find-contacts", "--limit", "11"},
		{"x", "--max-pages", "2"},
		{"x", "--max-pages", "-1"},
		{"x", "--all", "--max-pages", "-1"},
		{"x", "--limit", "ten"},
	} {
		srv, reqs := jobsFake(t, nil)
		out, _, code := runCLI(t, srv.URL, append([]string{"jobs", "search"}, args...)...)
		if code != exitcode.Usage || len(recordedSoFar(reqs)) != 0 || out != "" {
			t.Errorf("%v: exit %d, %d requests, stdout %q; want usage (2), none, nothing", args, code, len(recordedSoFar(reqs)), out)
		}
	}
}

// A --status that is only spaces must not crash the CLI.
func TestJobsSearchBlankStatus(t *testing.T) {
	srv, reqs := jobsFake(t, map[string]jobsReply{"": jobsOK(jobsPageBody("", 2, jobA))})
	defer func() {
		if r := recover(); r != nil {
			t.Errorf("jobs search --status ' ' panicked: %v", r)
		}
	}()
	_, errb, code := runCLI(t, srv.URL, "jobs", "search", "x", "--status", " ")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errb)
	}
	bmWant(t, recordedSoFar(reqs)[0], "POST", "/v1/jobs/search", map[string]any{"title": "x"})
}

func TestJobsSearchJSONIsTheAnswerUnchanged(t *testing.T) {
	page := `{"company_matches":[{"company":"Acme","matched":true},{"company":"Nope","matched":false}],"jobs":[` + jobA + `,` + jobB +
		`],"next_cursor":"c2","credits_used":2,"contacts_found":0,"extra_field":{"kept":[1,2.50]}}`
	srv, reqs := jobsFake(t, map[string]jobsReply{"": jobsOK(page)})
	out, errb, code := runCLI(t, srv.URL, "jobs", "search", "designer")
	if code != 0 || errb != "" {
		t.Fatalf("exit %d, stderr %q", code, errb)
	}
	if got, want := jobsCompact(t, out), jobsCompact(t, page); got != want {
		t.Fatalf("--json changed the answer:\n got %s\nwant %s", got, want)
	}
	if n := len(recordedSoFar(reqs)); n != 1 {
		t.Fatalf("%d requests without --all, want 1 (a next_cursor alone must not page)", n)
	}
}

func TestJobsSearchTableAndFooter(t *testing.T) {
	page := `{"company_matches":[{"company":"Acme","matched":true},{"company":"Hooli","matched":false}],"jobs":[` + jobA + `,` + jobB +
		`],"next_cursor":"c2","credits_used":2}`
	srv, _ := jobsFake(t, map[string]jobsReply{"": jobsOK(page)})
	out, errb, code := runCLIHuman(t, srv.URL, "jobs", "search", "designer")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errb)
	}
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if len(lines) != 3 {
		t.Fatalf("want a header and 2 rows, got:\n%s", out)
	}
	want := [][]string{
		{"TITLE", "COMPANY", "LOCATION", "WORKPLACE", "POSTED", "APPLY_URL"},
		{"Product Designer", "Acme", "Berlin", "remote", "2026-11-30", "https://boards.example.com/acme/1/apply"},
		{"UX Researcher", "Globex", "—", "—", "—", "https://jobs.example.com/globex/2"},
	}
	for i, w := range want {
		if got := jobsRow(lines[i]); strings.Join(got, "|") != strings.Join(w, "|") {
			t.Errorf("line %d = %q, want %q", i, got, w)
		}
	}
	for _, w := range []string{
		`no postings found for company "Hooli"`,
		"credits used: 2",
		"more results: --cursor c2, or --all",
	} {
		if !strings.Contains(errb, w) {
			t.Errorf("stderr lacks %q:\n%s", w, errb)
		}
	}
	if strings.Contains(errb, `"Acme"`) {
		t.Errorf("a matched company must not be reported:\n%s", errb)
	}
	if strings.Contains(out, "credits") {
		t.Errorf("the footer belongs on stderr, not stdout:\n%s", out)
	}
}

func TestJobsSearchTableLastPageHasNoCursorHint(t *testing.T) {
	srv, _ := jobsFake(t, map[string]jobsReply{"": jobsOK(jobsPageBody("", 2, jobA))})
	_, errb, code := runCLIHuman(t, srv.URL, "jobs", "search", "designer")
	if code != 0 || !strings.Contains(errb, "credits used: 2") || strings.Contains(errb, "more results") {
		t.Fatalf("exit %d, stderr:\n%s", code, errb)
	}
}

func TestJobsSearchEmptyWithDateHint(t *testing.T) {
	srv, _ := jobsFake(t, map[string]jobsReply{
		"": jobsOK(`{"jobs":[],"credits_used":2,"matches_without_date_filters":true,"company_matches":[{"company":"Acme","matched":false}]}`),
	})
	out, errb, code := runCLIHuman(t, srv.URL, "jobs", "search", "--company", "Acme", "--posted-within", "1d")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errb)
	}
	if out != "" {
		t.Errorf("no postings: stdout must be empty, got %q", out)
	}
	for _, w := range []string{"no postings match", "drop --posted-within or --first-seen-within", `no postings found for company "Acme"`, "credits used: 2"} {
		if !strings.Contains(errb, w) {
			t.Errorf("stderr lacks %q:\n%s", w, errb)
		}
	}

	// Without the field there is no date hint.
	srv, _ = jobsFake(t, map[string]jobsReply{"": jobsOK(`{"jobs":[],"credits_used":2}`)})
	_, errb, _ = runCLIHuman(t, srv.URL, "jobs", "search", "nothing")
	if !strings.Contains(errb, "no postings match") || strings.Contains(errb, "date filters") {
		t.Errorf("stderr:\n%s", errb)
	}
}

func TestJobsSearchQuietDropsTheFooter(t *testing.T) {
	srv, _ := jobsFake(t, map[string]jobsReply{"": jobsOK(jobsPageBody("c2", 2, jobA))})
	out, errb, code := runCLIHuman(t, srv.URL, "-q", "jobs", "search", "designer")
	if code != 0 || !strings.Contains(out, "Product Designer") || errb != "" {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, out, errb)
	}
}

// jobsThreePages: c2 and c3 follow the first page; the third is the last.
func jobsThreePages() map[string]jobsReply {
	return map[string]jobsReply{
		"":   jobsOK(`{"company_matches":[{"company":"Acme","matched":true}],"jobs":[` + jobA + `],"next_cursor":"c2","credits_used":2,"contacts_found":1}`),
		"c2": jobsOK(`{"jobs":[` + jobB + `],"next_cursor":"c3","credits_used":7,"contacts_found":1}`),
		"c3": jobsOK(`{"jobs":[` + jobC + `],"credits_used":2,"contacts_found":0}`),
	}
}

func TestJobsSearchAllMergesEveryPage(t *testing.T) {
	srv, reqs := jobsFake(t, jobsThreePages())
	out, errb, code := runCLI(t, srv.URL, "jobs", "search", "designer", "--all", "--limit", "1")
	if code != 0 || errb != "" {
		t.Fatalf("exit %d, stderr %q", code, errb)
	}
	got := recordedSoFar(reqs)
	if len(got) != 3 {
		t.Fatalf("%d requests, want 3", len(got))
	}
	bmWant(t, got[0], "POST", "/v1/jobs/search", map[string]any{"title": "designer", "limit": float64(1)})
	bmWant(t, got[1], "POST", "/v1/jobs/search", map[string]any{"title": "designer", "limit": float64(1), "cursor": "c2"})
	bmWant(t, got[2], "POST", "/v1/jobs/search", map[string]any{"title": "designer", "limit": float64(1), "cursor": "c3"})

	m := jobsDecode(t, out)
	if _, ok := m["next_cursor"]; ok {
		t.Errorf("every page read: no next_cursor, got %v", m["next_cursor"])
	}
	if m["credits_used"] != float64(11) || m["contacts_found"] != float64(2) {
		t.Errorf("credits_used %v, contacts_found %v; want 11 and 2 (summed)", m["credits_used"], m["contacts_found"])
	}
	jobs, _ := m["jobs"].([]any)
	if len(jobs) != 3 {
		t.Fatalf("%d jobs, want 3", len(jobs))
	}
	for i, id := range []string{"gh_1", "lv_2", "ab_3"} {
		if j, _ := jobs[i].(map[string]any); j["id"] != id {
			t.Errorf("job %d = %v, want id %s", i, jobs[i], id)
		}
	}
	// A job is kept as the API sent it, fields the CLI does not read included.
	if !strings.Contains(jobsCompact(t, out), `"people":[]`) {
		t.Errorf("job fields dropped:\n%s", out)
	}
	if cm, _ := m["company_matches"].([]any); len(cm) != 1 {
		t.Errorf("company_matches from the first page: %v", m["company_matches"])
	}
}

func TestJobsSearchAllHumanTableAndCredits(t *testing.T) {
	srv, _ := jobsFake(t, jobsThreePages())
	out, errb, code := runCLIHuman(t, srv.URL, "jobs", "search", "designer", "--all")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errb)
	}
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if len(lines) != 4 || strings.Count(out, "TITLE") != 1 {
		t.Fatalf("want one header and 3 rows:\n%s", out)
	}
	if !strings.Contains(errb, "credits used: 11") || strings.Contains(errb, "more results") {
		t.Errorf("stderr:\n%s", errb)
	}
}

func TestJobsSearchAllMaxPagesStopsWithResumeCursor(t *testing.T) {
	srv, reqs := jobsFake(t, jobsThreePages())
	out, errb, code := runCLI(t, srv.URL, "jobs", "search", "designer", "--all", "--max-pages", "2")
	if code != 0 || errb != "" {
		t.Fatalf("exit %d, stderr %q", code, errb)
	}
	if n := len(recordedSoFar(reqs)); n != 2 {
		t.Fatalf("%d requests, want 2", n)
	}
	m := jobsDecode(t, out)
	if m["next_cursor"] != "c3" || m["credits_used"] != float64(9) || len(m["jobs"].([]any)) != 2 {
		t.Errorf("next_cursor %v credits %v jobs %d; want c3, 9, 2", m["next_cursor"], m["credits_used"], len(m["jobs"].([]any)))
	}

	srv, _ = jobsFake(t, jobsThreePages())
	_, errb, code = runCLIHuman(t, srv.URL, "jobs", "search", "designer", "--all", "--max-pages", "2")
	if code != 0 || !strings.Contains(errb, "resume with: --cursor c3") || !strings.Contains(errb, "credits used: 9") {
		t.Errorf("exit %d, stderr:\n%s", code, errb)
	}

	// One page: the answer as the API sent it, its next_cursor included.
	srv, reqs = jobsFake(t, jobsThreePages())
	out, _, code = runCLI(t, srv.URL, "jobs", "search", "designer", "--all", "--max-pages", "1")
	if code != 0 || len(recordedSoFar(reqs)) != 1 || jobsDecode(t, out)["next_cursor"] != "c2" {
		t.Errorf("exit %d, %d requests, stdout %s", code, len(recordedSoFar(reqs)), out)
	}
}

// A cursor the API hands back unchanged ends the walk instead of looping.
func TestJobsSearchAllStopsOnARepeatedCursor(t *testing.T) {
	srv, reqs := jobsFake(t, map[string]jobsReply{"c1": jobsOK(jobsPageBody("c1", 2, jobA))})
	_, errb, code := runCLI(t, srv.URL, "jobs", "search", "x", "--all", "--cursor", "c1")
	if code != 0 || len(recordedSoFar(reqs)) != 1 {
		t.Fatalf("exit %d, %d requests: %s", code, len(recordedSoFar(reqs)), errb)
	}
}

func jobsDailyOnPage2() map[string]jobsReply {
	return map[string]jobsReply{
		"":   jobsOK(`{"jobs":[` + jobA + `],"next_cursor":"c2","credits_used":2}`),
		"c2": {status: 429, code: jobsDaily},
	}
}

func TestJobsSearchAllDailyLimitOnPage2JSON(t *testing.T) {
	srv, reqs := jobsFake(t, jobsDailyOnPage2())
	out, errb, code := runCLI(t, srv.URL, "jobs", "search", "designer", "--all")
	if code != exitcode.Limit {
		t.Fatalf("exit %d, want limit (5)", code)
	}
	if n := len(recordedSoFar(reqs)); n != 2 {
		t.Fatalf("%d requests, want 2 (no retry of the refused page)", n)
	}
	m := jobsDecode(t, out)
	if m["next_cursor"] != "c2" || m["credits_used"] != float64(2) || len(m["jobs"].([]any)) != 1 {
		t.Errorf("partial output: next_cursor %v credits %v jobs %v; want c2, 2, 1 job", m["next_cursor"], m["credits_used"], m["jobs"])
	}
	if prob := jobsDecode(t, errb); prob["code"] != jobsDaily {
		t.Errorf("stderr must be the problem document, got %s", errb)
	}
}

func TestJobsSearchAllDailyLimitOnPage2Human(t *testing.T) {
	srv, _ := jobsFake(t, jobsDailyOnPage2())
	out, errb, code := runCLIHuman(t, srv.URL, "jobs", "search", "designer", "--all")
	if code != exitcode.Limit {
		t.Fatalf("exit %d, want limit (5)", code)
	}
	if !strings.Contains(out, "Product Designer") {
		t.Errorf("page 1 must be printed:\n%s", out)
	}
	for _, w := range []string{"credits used: 2", "resume with: --cursor c2", "error: " + jobsDaily} {
		if !strings.Contains(errb, w) {
			t.Errorf("stderr lacks %q:\n%s", w, errb)
		}
	}
	if strings.Index(errb, "resume with") > strings.Index(errb, "error: ") {
		t.Errorf("the resume cursor should come before the error:\n%s", errb)
	}
}

func TestJobsSearchFirstPageFailurePrintsNothing(t *testing.T) {
	for _, all := range []bool{false, true} {
		args := []string{"jobs", "search", "designer"}
		if all {
			args = append(args, "--all")
		}
		srv, reqs := jobsFake(t, map[string]jobsReply{"": {status: 429, code: jobsDaily}})
		out, errb, code := runCLI(t, srv.URL, args...)
		if code != exitcode.Limit || out != "" || len(recordedSoFar(reqs)) != 1 {
			t.Errorf("--all=%v: exit %d, %d requests, stdout %q", all, code, len(recordedSoFar(reqs)), out)
		}
		if jobsDecode(t, errb)["code"] != jobsDaily {
			t.Errorf("--all=%v: stderr %s", all, errb)
		}

		srv, _ = jobsFake(t, map[string]jobsReply{"": {status: 429, code: jobsDaily}})
		out, errb, _ = runCLIHuman(t, srv.URL, args...)
		if out != "" || strings.Contains(errb, "credits used") || !strings.Contains(errb, "error: "+jobsDaily) {
			t.Errorf("--all=%v human: stdout %q, stderr %q", all, out, errb)
		}
	}
}

// Errors map to the CLI's exit codes, and a search is never sent twice: each
// one bills, so the command does not retry, whatever the API says.
func TestJobsSearchErrorsExitCodesAndNoRetry(t *testing.T) {
	cases := []struct {
		name string
		rep  jobsReply
		want int
	}{
		{"401", jobsReply{status: 401, code: "ERR::AUTH::INVALID_KEY"}, exitcode.Auth},
		{"402", jobsReply{status: 402, code: "ERR::LIMIT::QUOTA_EXCEEDED"}, exitcode.Limit},
		{"400", jobsReply{status: 400, code: "ERR::REQUEST::MISSING_PARAMETER"}, exitcode.Request},
		{"429 daily", jobsReply{status: 429, code: jobsDaily}, exitcode.Limit},
		{"429 rate retryable", jobsReply{status: 429, code: "ERR::LIMIT::RATE_LIMITED", retryable: true}, exitcode.Limit},
		{"500 retryable", jobsReply{status: 500, code: "ERR::INTERNAL::ERROR", retryable: true}, exitcode.Internal},
		{"503 retryable", jobsReply{status: 503, code: "ERR::INTERNAL::UNAVAILABLE", retryable: true}, exitcode.Internal},
		{"502 gateway page", jobsReply{status: 502, body: "<html>bad gateway</html>"}, exitcode.Internal},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			srv, reqs := jobsFake(t, map[string]jobsReply{"": c.rep})
			out, _, code := runCLI(t, srv.URL, "jobs", "search", "designer")
			if code != c.want {
				t.Errorf("exit %d, want %d", code, c.want)
			}
			if out != "" {
				t.Errorf("stdout %q, want nothing", out)
			}
			if n := len(recordedSoFar(reqs)); n != 1 {
				t.Errorf("%d requests, want 1: a search must not be retried", n)
			}
		})
	}
}

// No key: exit 3 before anything is sent.
func TestJobsSearchNoKey(t *testing.T) {
	prev := testKey
	testKey = ""
	defer func() { testKey = prev }()
	srv, reqs := jobsFake(t, nil)
	_, _, code := runCLI(t, srv.URL, "jobs", "search", "designer")
	if code != exitcode.Auth || len(recordedSoFar(reqs)) != 0 {
		t.Errorf("exit %d, %d requests; want auth (3), none", code, len(recordedSoFar(reqs)))
	}
}

func TestJobsSearchUndecodableAnswer(t *testing.T) {
	srv, _ := jobsFake(t, map[string]jobsReply{"": jobsOK(`not json`)})
	out, _, code := runCLI(t, srv.URL, "jobs", "search", "designer")
	if code != exitcode.Internal || out != "" {
		t.Errorf("exit %d, stdout %q", code, out)
	}
}

// A company's legal name may contain a comma; --company is never split.
func TestJobsSearchCompanyWithComma(t *testing.T) {
	r := jobsOnePage(t, "--company", "Stripe, Inc.", "--company", "Notion")
	bmWant(t, r, "POST", "/v1/jobs/search", map[string]any{
		"companies": []string{"Stripe, Inc.", "Notion"},
	})
}
