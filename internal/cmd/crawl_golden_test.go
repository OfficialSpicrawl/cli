package cmd

import "net/http"

// Golden cases for map and crawl. Generate the files with
//
//	GOLDEN_UPDATE=1 go test ./internal/cmd/ -run 'TestGolden/(map|crawl)'
//
// then review the diff. The request each command sends is asserted in crawl_test.go.

const (
	crMap = `{"url":"https://docs.example.com/","links":[{"url":"https://docs.example.com/","source":"links"},` +
		`{"url":"https://docs.example.com/docs/intro","lastmod":"2026-11-01","source":"sitemap"}],"total":2,"truncated":true,"complete":false,"credits_charged":3}`
	crCreated = `{"id":"0190f5c4-2b7a-7e10-8d3f-6a1c9e4b2d70","status":"running","url":"https://docs.example.com/","estimate_credits":200}`
	crRunning = `{"id":"0190f5c4-2b7a-7e10-8d3f-6a1c9e4b2d70","status":"running","url":"https://docs.example.com/","created_at":"2026-12-07T09:30:00Z","finished_at":null,` +
		`"counts":{"discovered":120,"queued":80,"done":38,"failed":1,"duplicate":1,"skipped_robots":0,"out_of_scope":14,"over_budget":0,"cancelled":0},` +
		`"truncated":false,"credits_used":39,"error":null}`
	crFailed = `{"id":"0190f5c4-2b7a-7e10-8d3f-6a1c9e4b2d71","status":"failed","url":"https://example.com/","created_at":"2026-12-07T09:30:00Z","finished_at":"2026-12-07T09:30:02Z",` +
		`"counts":{"discovered":1,"queued":0,"done":0,"failed":0,"duplicate":0,"skipped_robots":0,"out_of_scope":0,"over_budget":0,"cancelled":0},` +
		`"truncated":false,"credits_used":1,"error":"robots.txt unreachable"}`
	crPages = `{"data":[{"url":"https://docs.example.com/docs/intro","depth":1,"status":"done","reason":null,"target_status":200,"credits":1,"content":"# Intro\n","metadata":{},"finished_at":"2026-12-07T09:30:04Z"},` +
		`{"url":"https://docs.example.com/docs/gone","depth":2,"status":"failed","reason":"target returned 404","target_status":404,"credits":1,"metadata":{},"finished_at":"2026-12-07T09:30:05Z"}],"next_cursor":"eyJpZCI6MTAwfQ"}`
	crList = `{"data":[` + crRunning + `,` + crFailed + `]}`
)

func crServe(routes map[string]http.HandlerFunc) func() http.HandlerFunc { return goldenServe(routes) }

func init() {
	id := "0190f5c4-2b7a-7e10-8d3f-6a1c9e4b2d70"
	goldenAdd(
		goldenCase{name: "map/lines", args: []string{"map", "https://docs.example.com"}, server: crServe(map[string]http.HandlerFunc{"POST /v1/map": gJSON(200, crMap)})},
		goldenCase{name: "map/json", explicitJSON: true, args: []string{"map", "https://docs.example.com"}, server: crServe(map[string]http.HandlerFunc{"POST /v1/map": gJSON(200, crMap)})},
		goldenCase{name: "map/payment_required", args: []string{"map", "https://docs.example.com"}, stderr: true,
			server: crServe(map[string]http.HandlerFunc{"POST /v1/map": gProblem(402, "ERR::LIMIT::QUOTA_EXCEEDED", "out of credits")})},
		goldenCase{name: "crawl/start", args: []string{"crawl", "start", "https://docs.example.com", "--limit", "200"}, server: crServe(map[string]http.HandlerFunc{"POST /v1/crawl": gJSON(202, crCreated)})},
		goldenCase{name: "crawl/start_needs_limit", args: []string{"crawl", "start", "https://docs.example.com"}, stderr: true, server: pgNoCalls()},
		goldenCase{name: "crawl/start_conflict", args: []string{"crawl", "start", "https://docs.example.com", "--limit", "5"}, stderr: true,
			server: crServe(map[string]http.HandlerFunc{"POST /v1/crawl": gProblem(409, "ERR::REQUEST::CONFLICT", "2 crawls already running")})},
		goldenCase{name: "crawl/status", args: []string{"crawl", "status", id}, server: crServe(map[string]http.HandlerFunc{"GET /v1/crawl/{id}": gJSON(200, crRunning)})},
		goldenCase{name: "crawl/status_wait_failed", args: []string{"crawl", "status", "0190f5c4-2b7a-7e10-8d3f-6a1c9e4b2d71", "--wait", "--poll", "1ms"}, stderr: true,
			server: crServe(map[string]http.HandlerFunc{"GET /v1/crawl/{id}": gJSON(200, crFailed)})},
		goldenCase{name: "crawl/status_not_found", args: []string{"crawl", "status", id}, stderr: true, server: pgNoCalls()},
		goldenCase{name: "crawl/pages", args: []string{"crawl", "pages", id, "--status", "done"}, server: crServe(map[string]http.HandlerFunc{"GET /v1/crawl/{id}/pages": gJSON(200, crPages)})},
		goldenCase{name: "crawl/list", args: []string{"crawl", "list"}, server: crServe(map[string]http.HandlerFunc{"GET /v1/crawl": gJSON(200, crList)})},
		goldenCase{name: "crawl/cancel_needs_yes", args: []string{"crawl", "cancel", id}, stderr: true, server: pgNoCalls()},
		goldenCase{name: "crawl/cancel_yes", args: []string{"crawl", "cancel", id, "--yes"}, server: crServe(map[string]http.HandlerFunc{"POST /v1/crawl/{id}/cancel": gJSON(200, crRunning)})},

		goldenCase{name: "crawl_human/start", human: true, args: []string{"crawl", "start", "https://docs.example.com", "--limit", "200"}, server: crServe(map[string]http.HandlerFunc{"POST /v1/crawl": gJSON(202, crCreated)})},
		goldenCase{name: "crawl_human/status", human: true, args: []string{"crawl", "status", id}, server: crServe(map[string]http.HandlerFunc{"GET /v1/crawl/{id}": gJSON(200, crRunning)})},
		goldenCase{name: "crawl_human/status_wait_failed", human: true, args: []string{"crawl", "status", "0190f5c4-2b7a-7e10-8d3f-6a1c9e4b2d71", "--wait", "--poll", "1ms"},
			server: crServe(map[string]http.HandlerFunc{"GET /v1/crawl/{id}": gJSON(200, crFailed)})},
		goldenCase{name: "crawl_human/pages", human: true, args: []string{"crawl", "pages", id}, server: crServe(map[string]http.HandlerFunc{"GET /v1/crawl/{id}/pages": gJSON(200, crPages)})},
		goldenCase{name: "crawl_human/list", human: true, args: []string{"crawl", "list"}, server: crServe(map[string]http.HandlerFunc{"GET /v1/crawl": gJSON(200, crList)})},
		goldenCase{name: "crawl_human/list_empty", human: true, args: []string{"crawl", "list"}, server: crServe(map[string]http.HandlerFunc{"GET /v1/crawl": gJSON(200, `{"data":[]}`)})},
	)
}
