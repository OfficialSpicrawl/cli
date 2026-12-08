package cmd

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/OfficialSpicrawl/cli/internal/api"
	"github.com/OfficialSpicrawl/cli/internal/exitcode"
	"github.com/OfficialSpicrawl/cli/internal/output"
	"github.com/OfficialSpicrawl/cli/internal/ui"
)

// crawlTerminal are the crawl statuses at which polling stops.
var crawlTerminal = map[string]bool{"completed": true, "failed": true, "cancelled": true}

type crawlCounts struct {
	Discovered    int64 `json:"discovered"`
	Queued        int64 `json:"queued"`
	Done          int64 `json:"done"`
	Failed        int64 `json:"failed"`
	Duplicate     int64 `json:"duplicate"`
	SkippedRobots int64 `json:"skipped_robots"`
	OutOfScope    int64 `json:"out_of_scope"`
	OverBudget    int64 `json:"over_budget"`
	Cancelled     int64 `json:"cancelled"`
}

// crawlJob is the subset of Crawl the human renderer needs. JSON output
// always prints the API's body unchanged.
type crawlJob struct {
	ID          string      `json:"id"`
	Status      string      `json:"status"`
	URL         string      `json:"url"`
	CreatedAt   string      `json:"created_at"`
	FinishedAt  string      `json:"finished_at"`
	Counts      crawlCounts `json:"counts"`
	Truncated   bool        `json:"truncated"`
	CreditsUsed int64       `json:"credits_used"`
	Error       string      `json:"error"`
}

// ---- map --------------------------------------------------------------------

var (
	mapLimit      int
	mapInclude    []string
	mapExclude    []string
	mapSitemap    string
	mapSubdomains bool
	mapRender     bool
)

var mapCmd = &cobra.Command{
	Use:   "map <url>",
	Short: "List the URLs of a site without fetching them (POST /v1/map)",
	Long: `List the URLs of one site, from its sitemaps and the links on the start page.
Nothing but the discovery fetches is billed. The answer is immediate.

URLs are printed one per line, also when stdout is piped: the list is the
data. --json prints the API's answer unchanged (links with source and lastmod,
total, truncated, complete, credits_charged). Whether the list was cut at
--limit, or a sitemap could not be read, is reported on stderr.

--include and --exclude take path patterns where * matches any characters;
--exclude wins. --sitemap is include (default), skip (links only) or only
(sitemaps only).`,
	Example: `  spicrawl map https://docs.example.com
  spicrawl map https://docs.example.com --include '/docs/*' --exclude '/docs/old/*' --limit 500
  spicrawl map https://example.com --sitemap only --subdomains

  # Pick pages from the map and send them to a batch job
  spicrawl map https://docs.example.com --include '/docs/*' > urls.txt
  spicrawl batch submit urls.txt --format markdown --wait`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		body := map[string]any{"url": args[0]}
		f := cmd.Flags()
		if f.Changed("limit") {
			body["limit"] = mapLimit
		}
		if f.Changed("include") {
			body["include_paths"] = mapInclude
		}
		if f.Changed("exclude") {
			body["exclude_paths"] = mapExclude
		}
		if f.Changed("sitemap") {
			body["sitemap"] = mapSitemap
		}
		if f.Changed("subdomains") {
			body["allow_subdomains"] = mapSubdomains
		}
		if f.Changed("render") {
			body["js_render"] = mapRender
		}
		c, err := Client()
		if err != nil {
			return err
		}
		p := Printer()
		resp, err := c.Do(cmd.Context(), api.Request{Method: http.MethodPost, Path: "/v1/map", Body: body})
		if err != nil {
			return err
		}
		if flagJSON {
			return p.RawJSON(resp.Body)
		}
		p.JSON = false // the lines are the data: stderr's notes below are not a JSON problem document
		var m struct {
			Links []struct {
				URL string `json:"url"`
			} `json:"links"`
			Total          int  `json:"total"`
			Truncated      bool `json:"truncated"`
			Complete       bool `json:"complete"`
			CreditsCharged int  `json:"credits_charged"`
		}
		if err := resp.Decode(&m); err != nil {
			return err
		}
		w := bufio.NewWriter(p.Out)
		for _, l := range m.Links {
			fmt.Fprintln(w, l.URL)
		}
		if err := w.Flush(); err != nil {
			return err
		}
		if len(m.Links) == 0 {
			p.Info("no URLs found") // not data: stderr, so stdout stays empty
		}
		if m.Truncated {
			p.Warn("more URLs matched than --limit; raise --limit (up to 10000) or narrow with --include")
		}
		if !m.Complete {
			p.Warn("not every sitemap was read, so the list may be incomplete")
		}
		p.Info("%d URLs, %d credits", m.Total, m.CreditsCharged)
		return nil
	},
}

// ---- crawl ------------------------------------------------------------------

var crawlCmd = &cobra.Command{
	Use:   "crawl",
	Short: "Crawl a whole site and read every page (POST /v1/crawl)",
	Long: `Crawl a site in the background: it discovers pages from sitemaps and links and
fetches each one as markdown, html or text. Every page is billed as the scrape
it is; nothing is charged when you start. Page content stays readable for 72
hours after the crawl finishes. robots.txt is always honoured.

"start" begins a crawl (add --wait to follow it), "status" shows it, "pages"
reads its pages while it runs or after, "cancel" stops it and "list" shows
your 20 most recent crawls. To list a site's URLs without fetching them, use
"spicrawl map".`,
	Example: `  spicrawl crawl start https://docs.example.com --limit 200 --include '/docs/*' --wait
  spicrawl crawl pages 0190f5c4-2b7a-7e10-8d3f-6a1c9e4b2d70 --all --json | jq -r '.data[].content'`,
}

var (
	crawlStartLimit       int
	crawlStartDepth       int
	crawlStartInclude     []string
	crawlStartExclude     []string
	crawlStartSubdomains  bool
	crawlStartSitemap     string
	crawlStartIgnoreQuery bool
	crawlStartMaxCredits  int
	crawlStartFormat      string
	crawlStartMain        bool
	crawlStartLinks       bool
	crawlStartAI          string
	crawlStartAISchema    string
	crawlStartRender      bool
	crawlStartMode        string
	crawlStartWaitFor     string
	crawlStartWaitTimeout int
	crawlStartWait        bool
	crawlStartPoll        time.Duration
	crawlStartMaxWait     time.Duration
)

var crawlStartCmd = &cobra.Command{
	Use:   "start <url>",
	Short: "Start a crawl; with --wait, follow it until it finishes",
	Long: `Start a crawl and print its id and credit estimate. --limit, the most pages to
discover, is required and capped by your plan (100 on Free, 1,000 on Starter,
10,000 on Pro and Enterprise). The estimate is --limit times the price of one
page (1 credit, 3 with --render, plus 4 with --ai or --ai-schema): an upper bound, not a charge. --max-credits
is a hard cap: the crawl stops when the next page would pass it.

Two crawls can run at once; a third is refused with a 409.

--links adds each page's absolute links as "links". --ai or --ai-schema
(one of them, as on "spicrawl scrape") runs ai_extract on every page and adds
the result as "data"; it costs 4 credits more a page. --format, --main-content, --render, --mode, --wait-for and
--wait-for-timeout are how each page is fetched, as on "spicrawl scrape".
--wait polls until the crawl finishes and prints it (exit 11 if --max-wait
elapses first, exit 4 if it failed or was cancelled); resume with
"spicrawl crawl status <id> --wait".`,
	Example: `  spicrawl crawl start https://docs.example.com --limit 200 --max-depth 3 --include '/docs/*'
  spicrawl crawl start https://example.com --limit 50 --render --max-credits 200 --wait --max-wait 20m

  spicrawl crawl start https://example.com/blog --limit 30 --ai "title, author and date of the post" --wait
  spicrawl crawl start https://example.com --limit 30 --links --ai-schema @product.json

  # Capture the id for later
  id=$(spicrawl crawl start https://example.com --limit 100 --json | jq -r .id)`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		f := cmd.Flags()
		if !f.Changed("limit") || crawlStartLimit < 1 {
			return Usagef("--limit is required: the most pages to discover (at least 1, at most your plan's maximum)")
		}
		body := map[string]any{"url": args[0], "limit": crawlStartLimit}
		if f.Changed("max-depth") {
			body["max_depth"] = crawlStartDepth
		}
		if f.Changed("include") {
			body["include_paths"] = crawlStartInclude
		}
		if f.Changed("exclude") {
			body["exclude_paths"] = crawlStartExclude
		}
		if f.Changed("subdomains") {
			body["allow_subdomains"] = crawlStartSubdomains
		}
		if f.Changed("sitemap") {
			body["sitemap"] = crawlStartSitemap
		}
		if f.Changed("ignore-query") {
			body["ignore_query_params"] = crawlStartIgnoreQuery
		}
		if f.Changed("max-credits") {
			body["max_credits"] = crawlStartMaxCredits
		}
		opts := map[string]any{}
		for flag, set := range map[string]func(){
			"format":           func() { opts["response_format"] = crawlStartFormat },
			"main-content":     func() { opts["main_content_only"] = crawlStartMain },
			"render":           func() { opts["js_render"] = crawlStartRender },
			"mode":             func() { opts["mode"] = crawlStartMode },
			"wait-for":         func() { opts["wait_for"] = crawlStartWaitFor },
			"wait-for-timeout": func() { opts["timeout"] = crawlStartWaitTimeout },
		} {
			if f.Changed(flag) {
				set()
			}
		}
		if f.Changed("links") {
			opts["links"] = crawlStartLinks
		}
		// Same names as "spicrawl scrape": the prompt and the schema are alternatives.
		if crawlStartAI != "" && crawlStartAISchema != "" {
			return Usagef("--ai and --ai-schema are mutually exclusive: the API takes a prompt or a schema, not both")
		}
		if crawlStartAI != "" {
			opts["ai_extract"] = map[string]any{"prompt": crawlStartAI}
		}
		if crawlStartAISchema != "" {
			var schema map[string]any
			if err := decodeJSONArg("--ai-schema", crawlStartAISchema, &schema); err != nil {
				return err
			}
			opts["ai_extract"] = map[string]any{"schema": schema}
		}
		if len(opts) > 0 {
			body["scrape_options"] = opts
		}

		c, err := Client()
		if err != nil {
			return err
		}
		p := Printer()
		resp, err := c.Do(cmd.Context(), api.Request{Method: http.MethodPost, Path: "/v1/crawl", Body: body})
		if err != nil {
			return err
		}
		var created struct {
			ID              string `json:"id"`
			Status          string `json:"status"`
			URL             string `json:"url"`
			EstimateCredits int64  `json:"estimate_credits"`
		}
		if err := resp.Decode(&created); err != nil {
			return err
		}
		if crawlStartWait {
			p.Info("started crawl %s (estimate up to %d credits)", created.ID, created.EstimateCredits)
			return crawlWaitAndPrint(cmd, c, p, created.ID, crawlStartPoll, crawlStartMaxWait)
		}
		if p.JSON {
			return p.RawJSON(resp.Body)
		}
		fmt.Fprintf(p.Out, "%-12s %s\n%-12s %s\n%-12s %s\n%-12s up to %d\n", "id", created.ID, "status", created.Status,
			"url", created.URL, "credits", created.EstimateCredits)
		p.Info("\nnext: spicrawl crawl status %s --wait", created.ID)
		return nil
	},
}

var (
	crawlStatusWait    bool
	crawlStatusPoll    time.Duration
	crawlStatusMaxWait time.Duration
)

var crawlStatusCmd = &cobra.Command{
	Use:   "status <id>",
	Short: "Show a crawl and its page counts; --wait follows it to the end",
	Long: `Show GET /v1/crawl/{id}: its status (running, completed, cancelled or failed),
page counts and credits used. A crawl is failed when no page succeeded and
something went wrong; "error" says what.

With --wait, poll until the crawl finishes and print it. If --max-wait elapses
first it prints the last state seen and exits 11; a crawl that ends failed or
cancelled exits 4. --max-wait 0 waits forever. A 429 is honoured and transient
5xx answers and network errors are retried with backoff.`,
	Example: `  spicrawl crawl status 0190f5c4-2b7a-7e10-8d3f-6a1c9e4b2d70
  spicrawl crawl status "$id" --wait --max-wait 10m
  spicrawl crawl status "$id" --json | jq '.counts'`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := Client()
		if err != nil {
			return err
		}
		p := Printer()
		if crawlStatusWait {
			return crawlWaitAndPrint(cmd, c, p, args[0], crawlStatusPoll, crawlStatusMaxWait)
		}
		resp, err := c.DoWithRetry(cmd.Context(), api.Request{Path: crawlPath(args[0])}, 3)
		if err != nil {
			return err
		}
		return crawlPrint(p, resp)
	},
}

var (
	crawlPagesStatus string
	crawlPagesLimit  int
	crawlPagesCursor string
	crawlPagesAll    bool
)

var crawlPagesCmd = &cobra.Command{
	Use:   "pages <id>",
	Short: "Read a crawl's pages (GET /v1/crawl/{id}/pages)",
	Long: `Read the pages of a crawl, in discovery order, while it runs or after. A page
has a status (queued, fetching, done, failed, duplicate, skipped_robots,
over_budget, cancelled) and, only when done, its content in the crawl's
format, kept for 72 hours after the crawl finishes.

A done page also has links when the crawl was started with --links, and data
when it was started with --ai or --ai-schema.

JSON mode prints the API's page unchanged ({data, next_cursor}); human mode
prints a table without content. --all follows next_cursor to the end and, in
JSON mode, merges every page into one {data} answer.`,
	Example: `  spicrawl crawl pages 0190f5c4-2b7a-7e10-8d3f-6a1c9e4b2d70 --status failed

  # Every page's markdown, to a file
  spicrawl crawl pages "$id" --status done --all --json | jq -r '.data[] | "# " + .url + "\n" + .content' > site.md
`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := Client()
		if err != nil {
			return err
		}
		p := Printer()
		q := url.Values{}
		if crawlPagesStatus != "" {
			q.Set("status", crawlPagesStatus)
		}
		if cmd.Flags().Changed("limit") {
			q.Set("limit", strconv.Itoa(crawlPagesLimit))
		}
		cursor := crawlPagesCursor
		// ponytail: --all holds every page, content included, in memory;
		// stream per page if a crawl of 10,000 pages needs it.
		var all []json.RawMessage
		var raw []byte
		var next string
		for {
			if cursor != "" {
				q.Set("cursor", cursor)
			}
			resp, err := c.DoWithRetry(cmd.Context(), api.Request{Path: crawlPath(args[0]) + "/pages", Query: q}, 3)
			if err != nil {
				return err
			}
			var page struct {
				Data       []json.RawMessage `json:"data"`
				NextCursor string            `json:"next_cursor"`
			}
			if err := resp.Decode(&page); err != nil {
				return err
			}
			raw, next = resp.Body, page.NextCursor
			all = append(all, page.Data...)
			if !crawlPagesAll || next == "" {
				break
			}
			cursor = next
		}
		if p.JSON {
			if !crawlPagesAll {
				return p.RawJSON(raw)
			}
			return p.Value(map[string]any{"data": nonNil(all)})
		}
		if len(all) == 0 {
			p.Info("no pages")
		} else {
			rows := make([][]string, 0, len(all))
			for _, r := range all {
				var g struct {
					URL          string `json:"url"`
					Depth        int    `json:"depth"`
					Status       string `json:"status"`
					Reason       string `json:"reason"`
					TargetStatus *int   `json:"target_status"`
					Credits      int    `json:"credits"`
				}
				_ = json.Unmarshal(r, &g)
				st := g.Status
				if g.Reason != "" {
					st += " (" + g.Reason + ")"
				}
				hs := "-"
				if g.TargetStatus != nil {
					hs = strconv.Itoa(*g.TargetStatus)
				}
				rows = append(rows, []string{st, hs, strconv.Itoa(g.Depth), strconv.Itoa(g.Credits), g.URL})
			}
			p.Table([]string{"STATUS", "HTTP", "DEPTH", "CREDITS", "URL"}, rows)
		}
		if next != "" {
			p.Info("more pages: --cursor %s, or --all", next)
		}
		return nil
	},
}

func nonNil(a []json.RawMessage) []json.RawMessage {
	if a == nil {
		return []json.RawMessage{}
	}
	return a
}

var crawlCancelYes bool

var crawlCancelCmd = &cobra.Command{
	Use:   "cancel <id>",
	Short: "Stop a running crawl; queued pages are cancelled and not billed",
	Long: `Stop a running crawl and print it. Pages still queued become cancelled and are
not billed; a fetch already under way finishes and is billed. Pages already
fetched stay readable. This cannot be undone. Asks for confirmation on a
terminal; without a terminal you must pass --yes. A crawl that already
finished answers 409.`,
	Example: `  spicrawl crawl cancel 0190f5c4-2b7a-7e10-8d3f-6a1c9e4b2d70
  spicrawl crawl cancel "$id" --yes`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		id := args[0]
		if !crawlCancelYes {
			if !batchStdinIsTerminal() {
				return Usagef("refusing to cancel crawl %s without confirmation: cancelling cannot be undone; pass --yes", id)
			}
			fmt.Fprintf(stderr, "Cancel crawl %s? Queued pages will not be fetched; this cannot be undone. [y/N] ", id)
			line, _ := bufio.NewReader(batchStdin).ReadString('\n')
			if a := strings.ToLower(strings.TrimSpace(line)); a != "y" && a != "yes" {
				return Usagef("aborted: crawl %s was not cancelled", id)
			}
		}
		c, err := Client()
		if err != nil {
			return err
		}
		resp, err := c.Do(cmd.Context(), api.Request{Method: http.MethodPost, Path: crawlPath(id) + "/cancel"})
		if err != nil {
			return err
		}
		return crawlPrint(Printer(), resp)
	},
}

var crawlListCmd = &cobra.Command{
	Use:     "list",
	Short:   "Your 20 most recent crawls, newest first",
	Example: `  spicrawl crawl list --json | jq -r '.data[] | select(.status=="running") | .id'`,
	Args:    cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		c, err := Client()
		if err != nil {
			return err
		}
		p := Printer()
		resp, err := c.DoWithRetry(cmd.Context(), api.Request{Path: "/v1/crawl"}, 3)
		if err != nil {
			return err
		}
		if p.JSON {
			return p.RawJSON(resp.Body)
		}
		var list struct {
			Data []crawlJob `json:"data"`
		}
		if err := resp.Decode(&list); err != nil {
			return err
		}
		if len(list.Data) == 0 {
			p.Info("no crawls") // not data: stderr, so stdout stays empty
			return nil
		}
		rows := make([][]string, 0, len(list.Data))
		for _, j := range list.Data {
			rows = append(rows, []string{j.ID, j.Status, fmt.Sprintf("%d/%d", j.Counts.Done, j.Counts.Discovered),
				strconv.FormatInt(j.CreditsUsed, 10), j.CreatedAt, j.URL})
		}
		p.Table([]string{"ID", "STATUS", "DONE", "CREDITS", "CREATED", "URL"}, rows)
		return nil
	},
}

// ---- wait and rendering -------------------------------------------------------

func crawlPath(id string) string { return "/v1/crawl/" + url.PathEscape(id) }

func crawlPrint(p *output.Printer, resp *api.Response) error {
	if p.JSON {
		return p.RawJSON(resp.Body)
	}
	var j crawlJob
	if err := resp.Decode(&j); err != nil {
		return err
	}
	crawlHuman(p.Out, j)
	return nil
}

func crawlHuman(w io.Writer, j crawlJob) {
	kv := func(k, v string) {
		if v != "" {
			fmt.Fprintf(w, "%-12s %s\n", k, v)
		}
	}
	n := j.Counts
	kv("id", j.ID)
	kv("status", j.Status)
	kv("url", j.URL)
	kv("pages", fmt.Sprintf("%d discovered  %d done  %d queued  %d failed  %d duplicate", n.Discovered, n.Done, n.Queued, n.Failed, n.Duplicate))
	kv("skipped", fmt.Sprintf("%d robots  %d out of scope  %d over budget  %d cancelled", n.SkippedRobots, n.OutOfScope, n.OverBudget, n.Cancelled))
	kv("credits", strconv.FormatInt(j.CreditsUsed, 10)+" used")
	if j.Truncated {
		kv("truncated", "more pages were found than --limit allows")
	}
	kv("created", j.CreatedAt)
	kv("finished", j.FinishedAt)
	kv("error", output.PublicText(j.Error))
}

// crawlPollJob polls GET /v1/crawl/{id} every poll until the crawl is terminal,
// like batchWaitJob: a 429 waits for Retry-After, transient failures back off
// (five in a row give up), and when timeout (> 0) elapses it returns the last
// crawl seen with an ExitError{Code: Pending}.
func crawlPollJob(ctx context.Context, c *api.Client, p *output.Printer, id string, poll, timeout time.Duration) ([]byte, error) {
	if poll <= 0 {
		poll = time.Second
	}
	var deadline time.Time
	if timeout > 0 {
		deadline = time.Now().Add(timeout)
	}
	prog := batchNewProgress(p, id)
	defer prog.done()

	var last []byte
	var lastJob crawlJob
	failures := 0
	for {
		delay := poll
		resp, err := c.Do(ctx, api.Request{Path: crawlPath(id)})
		if err != nil {
			prob, isProb := api.AsProblem(err)
			if !(isProb && prob.Status == http.StatusTooManyRequests) {
				if failures++; !batchPollTransient(err) || failures >= batchWaitMaxFailures {
					return last, err
				}
				delay = min(poll<<failures, max(poll, 30*time.Second))
			}
			if isProb && prob.RetryAfterSeconds > 0 {
				delay = min(time.Duration(prob.RetryAfterSeconds)*time.Second, time.Minute)
			}
			prog.note("poll failed (%v); next poll in %s", err, delay)
		} else {
			failures = 0
			var j crawlJob
			if err := resp.Decode(&j); err != nil {
				return last, err
			}
			last, lastJob = resp.Body, j
			n := j.Counts
			prog.show(int(n.Discovered-n.Queued), int(n.Discovered), fmt.Sprintf(
				"crawl %s: %s discovered %d  done %d  queued %d  failed %d  credits %d",
				j.ID, j.Status, n.Discovered, n.Done, n.Queued, n.Failed, j.CreditsUsed))
			if crawlTerminal[j.Status] {
				return last, nil
			}
		}
		if !deadline.IsZero() {
			left := time.Until(deadline)
			if left <= 0 {
				status := lastJob.Status
				if status == "" {
					status = "unknown"
				}
				return last, &ExitError{Code: exitcode.Pending, Err: fmt.Errorf(
					"crawl %s is still %s after %s; resume with: spicrawl crawl status %s --wait", id, status, timeout, id)}
			}
			delay = min(delay, left)
		}
		t := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			t.Stop()
			return last, ctx.Err()
		case <-t.C:
		}
	}
}

func crawlWaitAndPrint(cmd *cobra.Command, c *api.Client, p *output.Printer, id string, poll, timeout time.Duration) error {
	start := time.Now()
	raw, werr := crawlPollJob(cmd.Context(), c, p, id, poll, timeout)
	if raw == nil {
		return werr
	}
	var j crawlJob
	if err := json.Unmarshal(raw, &j); err != nil {
		return fmt.Errorf("decode response: %w", err)
	}
	if p.JSON {
		if err := p.RawJSON(raw); err != nil {
			return err
		}
	} else {
		crawlHuman(p.Out, j)
	}
	if werr != nil {
		return werr
	}
	parts := []string{"crawl " + j.ID, j.Status, fmt.Sprintf("%d pages", j.Counts.Done)}
	if j.Counts.Failed > 0 {
		parts = append(parts, fmt.Sprintf("%d failed", j.Counts.Failed))
	}
	if j.CreditsUsed > 0 {
		parts = append(parts, fmt.Sprintf("%d credits", j.CreditsUsed))
	}
	p.UI().Done(j.Status == "completed", append(parts, ui.Elapsed(time.Since(start)))...)
	if !p.JSON {
		p.Info("\nnext: spicrawl crawl pages %s --all", j.ID)
	}
	if j.Status != "completed" {
		msg := fmt.Sprintf("crawl %s %s (%d pages fetched)", id, j.Status, j.Counts.Done)
		if j.Error != "" {
			msg += ": " + output.PublicText(j.Error)
		}
		return &ExitError{Code: exitcode.Request, Err: errors.New(msg)}
	}
	return nil
}

func init() {
	f := mapCmd.Flags()
	f.IntVar(&mapLimit, "limit", 1000, "most URLs to return, 1-10000")
	f.StringArrayVar(&mapInclude, "include", nil, "keep only paths that match, * matches any characters (repeatable)")
	f.StringArrayVar(&mapExclude, "exclude", nil, "drop paths that match; wins over --include (repeatable)")
	f.StringVar(&mapSitemap, "sitemap", "", "include (sitemaps and the start page's links, default), skip (links only) or only (sitemaps only)")
	f.BoolVar(&mapSubdomains, "subdomains", false, "also keep subdomains of the start host")
	f.BoolVar(&mapRender, "render", false, "render the start page in a browser before reading its links")
	rootCmd.AddCommand(mapCmd)

	s := crawlStartCmd.Flags()
	s.IntVar(&crawlStartLimit, "limit", 0, "most pages to discover (required; at most your plan's maximum)")
	s.IntVar(&crawlStartDepth, "max-depth", 3, "link hops from the start URL, 0-10 (sitemap pages count as depth 1)")
	s.StringArrayVar(&crawlStartInclude, "include", nil, "crawl only paths that match, * matches any characters (repeatable)")
	s.StringArrayVar(&crawlStartExclude, "exclude", nil, "skip paths that match; wins over --include (repeatable)")
	s.BoolVar(&crawlStartSubdomains, "subdomains", false, "also crawl subdomains of the start host")
	s.StringVar(&crawlStartSitemap, "sitemap", "", "include (sitemaps and links, default), skip (ignore sitemaps) or only (sitemap URLs, no links)")
	s.BoolVar(&crawlStartIgnoreQuery, "ignore-query", false, "treat URLs that differ only in the query string as one page")
	s.IntVar(&crawlStartMaxCredits, "max-credits", 0, "hard cap on credits; queued pages become over_budget when it is reached")
	s.StringVar(&crawlStartFormat, "format", "", "page format: markdown (default), html, text or json")
	s.BoolVar(&crawlStartMain, "main-content", false, "keep only the main article of each page")
	s.BoolVar(&crawlStartLinks, "links", false, "return each page's links (absolute URLs) as links on the page")
	s.StringVar(&crawlStartAI, "ai", "", "ai_extract prompt run on every page; the answer is data on the page (+4 credits a page)")
	s.StringVar(&crawlStartAISchema, "ai-schema", "", "ai_extract JSON Schema, as JSON or @file (instead of --ai; +4 credits a page)")
	s.BoolVar(&crawlStartRender, "render", false, "render each page in a browser (3 credits a page instead of 1)")
	s.StringVar(&crawlStartMode, "mode", "", "auto: escalate through tiers until one succeeds")
	s.StringVar(&crawlStartWaitFor, "wait-for", "", "CSS selector to wait for on each page")
	s.IntVar(&crawlStartWaitTimeout, "wait-for-timeout", 0, "cap on --wait-for, ms")
	s.BoolVar(&crawlStartWait, "wait", false, "poll until the crawl finishes, then print it")
	s.DurationVar(&crawlStartPoll, "poll", 5*time.Second, "with --wait: poll interval")
	s.DurationVar(&crawlStartMaxWait, "max-wait", 30*time.Minute, "with --wait: give up after this long (exit 11); 0 = never")

	t := crawlStatusCmd.Flags()
	t.BoolVar(&crawlStatusWait, "wait", false, "poll until the crawl finishes, then print it")
	t.DurationVar(&crawlStatusPoll, "poll", 5*time.Second, "with --wait: poll interval")
	t.DurationVar(&crawlStatusMaxWait, "max-wait", 30*time.Minute, "with --wait: give up after this long (exit 11); 0 = never")

	g := crawlPagesCmd.Flags()
	g.StringVar(&crawlPagesStatus, "status", "", "only pages in this status: queued|fetching|done|failed|duplicate|skipped_robots|over_budget|cancelled")
	g.IntVar(&crawlPagesLimit, "limit", 50, "pages per request, 1-200")
	g.StringVar(&crawlPagesCursor, "cursor", "", "resume from a previous page's next_cursor")
	g.BoolVar(&crawlPagesAll, "all", false, "follow next_cursor to the last page")

	crawlCancelCmd.Flags().BoolVarP(&crawlCancelYes, "yes", "y", false, "do not ask for confirmation (required without a terminal)")

	crawlCmd.AddCommand(crawlStartCmd, crawlStatusCmd, crawlPagesCmd, crawlCancelCmd, crawlListCmd)
	rootCmd.AddCommand(crawlCmd)
}
