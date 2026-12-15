package cmd

import "net/http"

// Golden cases for audit. Generate the files with
//
//	GOLDEN_UPDATE=1 go test ./internal/cmd/ -run 'TestGolden/audit'
//
// then review the diff. The request each command sends is asserted in audit_test.go.

const (
	auCreated = `{"id":"0190f5c4-2b7a-7e10-8d3f-6a1c9e4b2d70","status":"queued","status_url":"/v1/audit/0190f5c4-2b7a-7e10-8d3f-6a1c9e4b2d70","estimate_credits":45}`
	auRunning = `{"id":"0190f5c4-2b7a-7e10-8d3f-6a1c9e4b2d70","status":"running","url":"https://shop.example/","preset":"full","region":"global",` +
		`"created_at":"2026-12-15T09:30:00Z","started_at":"2026-12-15T09:30:01Z","completed_at":null,"credits":6,"error":null,"report":null}`
	auFailed = `{"id":"0190f5c4-2b7a-7e10-8d3f-6a1c9e4b2d71","status":"failed","url":"https://shop.example/","preset":"full","region":"global",` +
		`"created_at":"2026-12-15T09:30:00Z","started_at":"2026-12-15T09:30:01Z","completed_at":"2026-12-15T09:31:00Z","credits":2,` +
		`"error":{"code":"OUT_OF_CREDITS","message":"the workspace ran out of credits"},"report":null}`
	// The report holds control characters in site text on purpose: the human view must not pass them on.
	auDone = `{"id":"0190f5c4-2b7a-7e10-8d3f-6a1c9e4b2d72","status":"completed","url":"https://shop.example/","preset":"full","region":"IN",` +
		`"created_at":"2026-12-15T09:30:00Z","started_at":"2026-12-15T09:30:01Z","completed_at":"2026-12-15T09:33:00Z","credits":12,"error":null,"report":{` +
		`"id":"0190f5c4-2b7a-7e10-8d3f-6a1c9e4b2d72","status":"completed","url":"https://shop.example/","preset":"full","region":"IN","credits":12,"ruleset_version":"2026-12-01",` +
		`"summary":{"high":1,"medium":1,"low":0,"info":1},` +
		`"findings":[` +
		`{"code":"DOMAIN_NAME_MISMATCH","category":"compliance","severity":"info","title":"Name differs","detail":"d","evidence":[]},` +
		`{"code":"POLICY_REFUND_MISSING","category":"compliance","severity":"high","title":"No refund page","detail":"d","evidence":[{"url":"https://shop.example/","fetched_at":"2026-12-15T09:31:00Z"}]},` +
		`{"code":"CONTENT_CLAIM","category":"brand","severity":"medium","title":"Claim\u001b]0;pwned\u0007 on page","detail":"d","evidence":[{"url":"https://shop.example/about","quote":"q","fetched_at":"2026-12-15T09:31:00Z"}]}],` +
		`"pages":[{"type":"refund","status":"missing"},{"type":"terms","status":"found","url":"https://shop.example/terms","http_status":200}],` +
		`"business":{"declared":null,"observed":{"names":[],"emails":[],"phones":[],"addresses":[],"currencies":[],"social_links":[]},"name_match":"unknown"},` +
		`"domain":{"https":true,"redirects":[]},` +
		`"socials":[{"url":"https://www.linkedin.com/company/shop","platform":"linkedin","status":"ok","links_back":true,"posts":[],"last_post_at":"","posts_last_30d":3},` +
		`{"url":"https://www.instagram.com/shop","platform":"instagram","status":"blocked","links_back":false,"posts":[],"last_post_at":"","posts_last_30d":null}],` +
		`"coverage":[{"source":"https://www.instagram.com/shop","status":"blocked","reason":"login wall"},{"source":"rdap","status":"unavailable","reason":"registry did not answer"}],` +
		`"screenshots":[],"changes":null}}`
	auList = `{"data":[` + auRunning + `,` + auFailed + `],"next_cursor":"abc"}`
)

func init() {
	id := "0190f5c4-2b7a-7e10-8d3f-6a1c9e4b2d70"
	doneID := "0190f5c4-2b7a-7e10-8d3f-6a1c9e4b2d72"
	failID := "0190f5c4-2b7a-7e10-8d3f-6a1c9e4b2d71"
	goldenAdd(
		goldenCase{name: "audit/start", args: []string{"audit", "start", "https://shop.example"}, server: crServe(map[string]http.HandlerFunc{"POST /v1/audit": gJSON(202, auCreated)})},
		goldenCase{name: "audit/start_conflict", args: []string{"audit", "start", "https://shop.example"}, stderr: true,
			server: crServe(map[string]http.HandlerFunc{"POST /v1/audit": gProblem(409, "ERR::REQUEST::CONFLICT", "2 audits already running")})},
		goldenCase{name: "audit/start_too_many_socials", args: []string{"audit", "start", "https://shop.example", "--social", "a", "--social", "b", "--social", "c", "--social", "d", "--social", "e", "--social", "f"},
			stderr: true, server: pgNoCalls()},
		goldenCase{name: "audit/status", args: []string{"audit", "status", id}, server: crServe(map[string]http.HandlerFunc{"GET /v1/audit/{id}": gJSON(200, auRunning)})},
		goldenCase{name: "audit/status_wait_failed", args: []string{"audit", "status", failID, "--wait", "--poll", "1ms"}, stderr: true,
			server: crServe(map[string]http.HandlerFunc{"GET /v1/audit/{id}": gJSON(200, auFailed)})},
		goldenCase{name: "audit/report", args: []string{"audit", "report", doneID}, server: crServe(map[string]http.HandlerFunc{"GET /v1/audit/{id}": gJSON(200, auDone)})},
		goldenCase{name: "audit/list", args: []string{"audit", "list"}, server: crServe(map[string]http.HandlerFunc{"GET /v1/audit": gJSON(200, auList)})},
		goldenCase{name: "audit/cancel_needs_yes", args: []string{"audit", "cancel", id}, stderr: true, server: pgNoCalls()},
		goldenCase{name: "audit/cancel_yes", args: []string{"audit", "cancel", id, "--yes"}, server: crServe(map[string]http.HandlerFunc{"POST /v1/audit/{id}/cancel": gJSON(200, auRunning)})},

		goldenCase{name: "audit_human/start", human: true, args: []string{"audit", "start", "https://shop.example"}, server: crServe(map[string]http.HandlerFunc{"POST /v1/audit": gJSON(202, auCreated)})},
		goldenCase{name: "audit_human/status", human: true, args: []string{"audit", "status", id}, server: crServe(map[string]http.HandlerFunc{"GET /v1/audit/{id}": gJSON(200, auRunning)})},
		goldenCase{name: "audit_human/status_wait_failed", human: true, args: []string{"audit", "status", failID, "--wait", "--poll", "1ms"},
			server: crServe(map[string]http.HandlerFunc{"GET /v1/audit/{id}": gJSON(200, auFailed)})},
		goldenCase{name: "audit_human/report", human: true, args: []string{"audit", "report", doneID}, server: crServe(map[string]http.HandlerFunc{"GET /v1/audit/{id}": gJSON(200, auDone)})},
		goldenCase{name: "audit_human/status_wait_done", human: true, args: []string{"audit", "status", doneID, "--wait", "--poll", "1ms"},
			server: crServe(map[string]http.HandlerFunc{"GET /v1/audit/{id}": gJSON(200, auDone)})},
		goldenCase{name: "audit_human/list", human: true, args: []string{"audit", "list"}, server: crServe(map[string]http.HandlerFunc{"GET /v1/audit": gJSON(200, auList)})},
		goldenCase{name: "audit_human/list_empty", human: true, args: []string{"audit", "list"}, server: crServe(map[string]http.HandlerFunc{"GET /v1/audit": gJSON(200, `{"data":[],"next_cursor":null}`)})},
	)
}
