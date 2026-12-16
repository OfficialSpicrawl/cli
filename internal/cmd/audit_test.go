package cmd

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/OfficialSpicrawl/cli/internal/exitcode"
)

const auID = "0190f5c4-2b7a-7e10-8d3f-6a1c9e4b2d70"

func TestAuditStartRequest(t *testing.T) {
	base, reqs := crFake(t, map[string]pgReply{"POST /v1/audit": {202, auCreated}})
	out, errOut, code := crRun(t, base, "--json", "audit", "start", "https://shop.example",
		"--preset", "compliance", "--region", "IN", "--legal-name", "Acme Pvt Ltd", "--category", "apparel", "--country", "IN",
		"--product", "shirts", "--product", "shoes", "--social", "https://x.com/acme", "--social", "https://www.linkedin.com/company/acme",
		"--max-pages", "8", "--screenshots", "--posts-limit", "0", "--include-content=false")
	if code != 0 {
		t.Fatalf("exit %d %s", code, errOut)
	}
	if !strings.Contains(bmCompact(out), `"estimate_credits":45`) {
		t.Fatalf("--json must print the answer unchanged, got %s", out)
	}
	r := recordedSoFar(reqs)[0]
	if r.Method != "POST" || r.Path != "/v1/audit" {
		t.Fatalf("%s %s", r.Method, r.Path)
	}
	b, _ := json.Marshal(pgJSONBody(t, r))
	want := `{"declared":{"category":"apparel","country":"IN","legal_name":"Acme Pvt Ltd","products":["shirts","shoes"]},"include_content":false,"max_pages":8,` +
		`"posts_limit":0,"preset":"compliance","region":"IN","screenshots":true,"socials":["https://x.com/acme","https://www.linkedin.com/company/acme"],"url":"https://shop.example"}`
	if string(b) != want {
		t.Fatalf("body %s, want %s", b, want)
	}
}

func TestAuditStartSendsOnlyTheURLByDefault(t *testing.T) {
	base, reqs := crFake(t, map[string]pgReply{"POST /v1/audit": {202, auCreated}})
	crRun(t, base, "audit", "start", "https://shop.example")
	bmWant(t, recordedSoFar(reqs)[0], "POST", "/v1/audit", map[string]any{"url": "https://shop.example"})
}

func TestAuditStartRefusesSixSocialsAndSendsNothing(t *testing.T) {
	base, reqs := crFake(t, map[string]pgReply{"POST /v1/audit": {202, auCreated}})
	_, errOut, code := crRun(t, base, "audit", "start", "https://shop.example",
		"--social", "a", "--social", "b", "--social", "c", "--social", "d", "--social", "e", "--social", "f")
	if code != exitcode.Usage || len(recordedSoFar(reqs)) != 0 {
		t.Fatalf("exit %d, %d requests: %s", code, len(recordedSoFar(reqs)), errOut)
	}
}

func TestAuditStartWaitPrintsReport(t *testing.T) {
	var n atomic.Int32
	srv, _ := newRecordingServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == "POST" {
			w.WriteHeader(202)
			fmt.Fprint(w, auCreated)
			return
		}
		if n.Add(1) < 2 {
			fmt.Fprint(w, auRunning)
			return
		}
		fmt.Fprint(w, auDone)
	})
	out, errOut, code := crHuman(t, srv.URL, "audit", "start", "https://shop.example", "--wait", "--poll", "1ms")
	if code != 0 {
		t.Fatalf("exit %d %s", code, errOut)
	}
	for _, want := range []string{"1 high  1 medium  0 low  1 info", "POLICY_REFUND_MISSING", "Could NOT be checked", "Required pages", "Social profiles"} {
		if !strings.Contains(out, want) {
			t.Fatalf("report lacks %q:\n%s", want, out)
		}
	}
	// high comes before medium before info
	if !(strings.Index(out, "HIGH") < strings.Index(out, "MEDIUM") && strings.Index(out, "MEDIUM") < strings.Index(out, "INFO")) {
		t.Fatalf("findings are not ordered high to info:\n%s", out)
	}
	for _, bad := range []string{"verdict", "score", "pass", "\x1b", "\a"} {
		if strings.Contains(strings.ToLower(out), bad) {
			t.Fatalf("report contains %q:\n%q", bad, out)
		}
	}
}

func TestAuditWaitFailedExits4AndGiveUpExits11(t *testing.T) {
	base, _ := crFake(t, map[string]pgReply{"GET /v1/audit/" + auID: {200, auFailed}})
	_, errOut, code := crRun(t, base, "audit", "status", auID, "--wait", "--poll", "1ms")
	if code != exitcode.Request || !strings.Contains(errOut, "ran out of credits") {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	base, _ = crFake(t, map[string]pgReply{"GET /v1/audit/" + auID: {200, auRunning}})
	out, errOut, code := crRun(t, base, "audit", "status", auID, "--wait", "--poll", "5ms", "--max-wait", "30ms")
	if code != exitcode.Pending || !strings.Contains(errOut, "spicrawl audit status "+auID+" --wait") || !strings.Contains(out, "running") {
		t.Fatalf("exit %d: %s | %s", code, out, errOut)
	}
}

func TestAuditReportExitCodes(t *testing.T) {
	base, _ := crFake(t, map[string]pgReply{"GET /v1/audit/" + auID: {200, auRunning}})
	if _, _, code := crRun(t, base, "audit", "report", auID); code != exitcode.Pending {
		t.Fatalf("running: exit %d, want 11", code)
	}
	base, _ = crFake(t, map[string]pgReply{"GET /v1/audit/" + auID: {200, auFailed}})
	if _, _, code := crRun(t, base, "audit", "report", auID); code != exitcode.Request {
		t.Fatalf("failed: exit %d, want 4", code)
	}
}

func TestAuditListQueryAndAll(t *testing.T) {
	var n atomic.Int32
	srv, reqs := newRecordingServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if n.Add(1) == 1 {
			fmt.Fprint(w, `{"data":[`+auRunning+`],"next_cursor":"c2"}`)
			return
		}
		fmt.Fprint(w, `{"data":[`+auFailed+`],"next_cursor":null}`)
	})
	out, errOut, code := crRun(t, srv.URL, "--json", "audit", "list", "--limit", "1", "--all")
	got := recordedSoFar(reqs)
	if code != 0 || len(got) != 2 || got[0].Query != "limit=1" || !strings.Contains(got[1].Query, "cursor=c2") {
		t.Fatalf("exit %d, requests %+v: %s", code, got, errOut)
	}
	var merged struct{ Data []any }
	if err := json.Unmarshal([]byte(out), &merged); err != nil || len(merged.Data) != 2 {
		t.Fatalf("merged %s (%v)", out, err)
	}
}

func TestAuditCancel(t *testing.T) {
	base, reqs := crFake(t, map[string]pgReply{"POST /v1/audit/" + auID + "/cancel": {200, auRunning}})
	_, errOut, code := crRun(t, base, "audit", "cancel", auID)
	if code != exitcode.Usage || !strings.Contains(errOut, "pass --yes") || len(recordedSoFar(reqs)) != 0 {
		t.Fatalf("exit %d, %s", code, errOut)
	}
	if _, _, code = crRun(t, base, "audit", "cancel", auID, "--yes"); code != 0 || len(recordedSoFar(reqs)) != 1 {
		t.Fatalf("exit %d", code)
	}
}

func TestAuditReportJSONIsUnchanged(t *testing.T) {
	base, _ := crFake(t, map[string]pgReply{"GET /v1/audit/" + auID: {200, auDone}})
	out, _, code := crRun(t, base, "--json", "audit", "report", auID)
	if code != 0 || !strings.Contains(bmCompact(out), `"ruleset_version":"2026-12-01"`) {
		t.Fatalf("exit %d: %s", code, out)
	}
}
