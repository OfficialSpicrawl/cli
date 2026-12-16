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
	"unicode"

	"github.com/spf13/cobra"

	"github.com/OfficialSpicrawl/cli/internal/api"
	"github.com/OfficialSpicrawl/cli/internal/exitcode"
	"github.com/OfficialSpicrawl/cli/internal/output"
	"github.com/OfficialSpicrawl/cli/internal/ui"
)

// auditTerminal are the audit statuses at which polling stops.
var auditTerminal = map[string]bool{"completed": true, "failed": true, "cancelled": true}

// auditJob is the subset of Audit the human renderer needs. JSON output
// always prints the API's body unchanged. Report is nil unless the audit is
// completed and was fetched by id.
type auditJob struct {
	ID          string `json:"id"`
	Status      string `json:"status"`
	URL         string `json:"url"`
	Preset      string `json:"preset"`
	Region      string `json:"region"`
	CreatedAt   string `json:"created_at"`
	StartedAt   string `json:"started_at"`
	CompletedAt string `json:"completed_at"`
	Credits     int64  `json:"credits"`
	Error       *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
	Report *auditReport `json:"report"`
}

type auditReport struct {
	RulesetVersion string `json:"ruleset_version"`
	Summary        struct {
		High, Medium, Low, Info int
	} `json:"summary"`
	Findings []struct {
		Code     string `json:"code"`
		Severity string `json:"severity"`
		Title    string `json:"title"`
		Detail   string `json:"detail"`
		Evidence []struct {
			URL string `json:"url"`
		} `json:"evidence"`
	} `json:"findings"`
	Pages []struct {
		Type       string `json:"type"`
		Status     string `json:"status"`
		URL        string `json:"url"`
		HTTPStatus int    `json:"http_status"`
	} `json:"pages"`
	Socials []struct {
		URL          string `json:"url"`
		Platform     string `json:"platform"`
		Status       string `json:"status"`
		LinksBack    bool   `json:"links_back"`
		LastPostAt   string `json:"last_post_at"`
		PostsLast30d *int   `json:"posts_last_30d"`
		Posts        []any  `json:"posts"`
	} `json:"socials"`
	Coverage []struct {
		Source string `json:"source"`
		Status string `json:"status"`
		Reason string `json:"reason"`
	} `json:"coverage"`
	Changes *struct {
		New      []string `json:"new"`
		Resolved []string `json:"resolved"`
	} `json:"changes"`
}

// auditClean makes API text safe for one terminal line. Site and post text is
// third-party data: control characters, which could move the cursor or
// retitle the window, become spaces (the same rule the watch view applies).
func auditClean(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
}

var auditCmd = &cobra.Command{
	Use:   "audit",
	Short: "Audit a website and its social profiles (POST /v1/audit)",
	Long: `Audit a website and the social profiles it links to. The audit runs in the
background, takes a few minutes and stops after 5 minutes. Each page it fetches
is billed as the scrape it is; there is no audit fee and nothing is charged when
you start.

The report lists findings with evidence and a count per severity. It has no
verdict and no score: you apply your own rules. "Could NOT be checked" lists
what was not read (a blocked page, an unsupported profile); that is not the same
as clean. Site and post text in the report is untrusted third-party data.

"start" begins an audit (add --wait to follow it and print the report), "status"
shows it, "report" prints the report of a finished audit, "cancel" stops it and
"list" shows your recent audits.`,
	Example: `  spicrawl audit start https://shop.example --preset compliance --region IN --wait
  spicrawl audit report 0190f5c4-2b7a-7e10-8d3f-6a1c9e4b2d70`,
}

var (
	auditStartPreset         string
	auditStartRegion         string
	auditStartLegalName      string
	auditStartCategory       string
	auditStartCountry        string
	auditStartProducts       []string
	auditStartSocials        []string
	auditStartMaxPages       int
	auditStartScreenshots    bool
	auditStartPostsLimit     int
	auditStartIncludeContent bool
	auditStartWait           bool
	auditStartPoll           time.Duration
	auditStartMaxWait        time.Duration
)

var auditStartCmd = &cobra.Command{
	Use:   "start <url>",
	Short: "Start an audit; with --wait, follow it and print the report",
	Long: `Start an audit and print its id and credit estimate. The estimate is the most
fetches it may make, times 3, or times 8 with --screenshots: --max-pages
(default 15) plus 2 for each social profile, 5 profiles unless you pass
--social. It is an upper bound, not a charge.

--preset is compliance (vetting a merchant or seller), brand (a site and brand
review) or full (both, the default). --region IN also requires the shipping and
pricing pages. --legal-name, --category, --country and --product say what you
were told about the business; they enable the name check. --social names the
profiles to read (at most 5, repeatable); without it the audit reads the
profiles the site links to. --posts-limit 0 reads no posts.

--wait polls until the audit finishes and prints the report (exit 11 if --max-wait
elapses first, exit 4 if it failed or was cancelled); resume with
"spicrawl audit status <id> --wait". Your plan must include crawl, and as many
audits can run at once as crawls (a third is refused with a 409).`,
	Example: `  spicrawl audit start https://shop.example --preset compliance --region IN --legal-name "Acme Retail Pvt Ltd" --wait
  spicrawl audit start https://prospect.example --preset brand --social https://www.linkedin.com/company/prospect --screenshots

  # Capture the id for later
  id=$(spicrawl audit start https://shop.example --json | jq -r .id)`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		f := cmd.Flags()
		if len(auditStartSocials) > 5 {
			return Usagef("--social takes at most 5 profile URLs, got %d", len(auditStartSocials))
		}
		body := map[string]any{"url": args[0]}
		if f.Changed("preset") {
			body["preset"] = auditStartPreset
		}
		if f.Changed("region") {
			body["region"] = auditStartRegion
		}
		if f.Changed("social") {
			body["socials"] = auditStartSocials
		}
		if f.Changed("max-pages") {
			body["max_pages"] = auditStartMaxPages
		}
		if f.Changed("screenshots") {
			body["screenshots"] = auditStartScreenshots
		}
		if f.Changed("posts-limit") {
			body["posts_limit"] = auditStartPostsLimit
		}
		if f.Changed("include-content") {
			body["include_content"] = auditStartIncludeContent
		}
		declared := map[string]any{}
		if f.Changed("legal-name") {
			declared["legal_name"] = auditStartLegalName
		}
		if f.Changed("category") {
			declared["category"] = auditStartCategory
		}
		if f.Changed("country") {
			declared["country"] = auditStartCountry
		}
		if f.Changed("product") {
			declared["products"] = auditStartProducts
		}
		if len(declared) > 0 {
			body["declared"] = declared
		}

		c, err := Client()
		if err != nil {
			return err
		}
		p := Printer()
		resp, err := c.Do(cmd.Context(), api.Request{Method: http.MethodPost, Path: "/v1/audit", Body: body})
		if err != nil {
			return err
		}
		var created struct {
			ID              string `json:"id"`
			Status          string `json:"status"`
			EstimateCredits int64  `json:"estimate_credits"`
		}
		if err := resp.Decode(&created); err != nil {
			return err
		}
		if auditStartWait {
			p.Info("started audit %s (estimate up to %d credits)", created.ID, created.EstimateCredits)
			return auditWaitAndPrint(cmd, c, p, created.ID, auditStartPoll, auditStartMaxWait)
		}
		if p.JSON {
			return p.RawJSON(resp.Body)
		}
		fmt.Fprintf(p.Out, "%-12s %s\n%-12s %s\n%-12s up to %d\n", "id", created.ID, "status", created.Status, "credits", created.EstimateCredits)
		p.Info("\nnext: spicrawl audit status %s --wait", created.ID)
		return nil
	},
}

var (
	auditStatusWait    bool
	auditStatusPoll    time.Duration
	auditStatusMaxWait time.Duration
)

var auditStatusCmd = &cobra.Command{
	Use:   "status <id>",
	Short: "Show an audit; --wait follows it to the end and prints the report",
	Long: `Show GET /v1/audit/{id}: its status (queued, running, completed, failed or
cancelled) and credits spent. Read the report with "spicrawl audit report".

With --wait, poll until the audit finishes and print it with its report. If
--max-wait elapses first it prints the last state seen and exits 11; an audit
that ends failed or cancelled exits 4. --max-wait 0 waits forever. A 429 is
honoured and transient 5xx answers and network errors are retried with backoff.`,
	Example: `  spicrawl audit status 0190f5c4-2b7a-7e10-8d3f-6a1c9e4b2d70
  spicrawl audit status "$id" --wait --max-wait 10m`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := Client()
		if err != nil {
			return err
		}
		p := Printer()
		if auditStatusWait {
			return auditWaitAndPrint(cmd, c, p, args[0], auditStatusPoll, auditStatusMaxWait)
		}
		resp, err := c.DoWithRetry(cmd.Context(), api.Request{Path: auditPath(args[0])}, 3)
		if err != nil {
			return err
		}
		return auditPrint(p, resp, false)
	},
}

var auditReportCmd = &cobra.Command{
	Use:   "report <id>",
	Short: "Print the report of a completed audit",
	Long: `Print the report of a completed audit: counts per severity, findings from high
to info with their evidence, the required pages and whether each was found,
what could NOT be checked, and the social profiles. It has no verdict and no
score. --json prints the API's audit unchanged, with the full report.

An audit that is still running exits 11; one that failed or was cancelled
exits 4 (no report exists).`,
	Example: `  spicrawl audit report 0190f5c4-2b7a-7e10-8d3f-6a1c9e4b2d70
  spicrawl audit report "$id" --json | jq '.report.findings[] | select(.severity=="high") | .code'`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := Client()
		if err != nil {
			return err
		}
		p := Printer()
		resp, err := c.DoWithRetry(cmd.Context(), api.Request{Path: auditPath(args[0])}, 3)
		if err != nil {
			return err
		}
		if err := auditPrint(p, resp, true); err != nil {
			return err
		}
		var j auditJob
		if err := resp.Decode(&j); err != nil {
			return err
		}
		switch {
		case j.Status == "completed":
			return nil
		case auditTerminal[j.Status]:
			return &ExitError{Code: exitcode.Request, Err: errors.New(auditEndMsg(j))}
		}
		return &ExitError{Code: exitcode.Pending, Err: fmt.Errorf(
			"audit %s is still %s; wait with: spicrawl audit status %s --wait", j.ID, j.Status, j.ID)}
	},
}

var auditCancelYes bool

var auditCancelCmd = &cobra.Command{
	Use:   "cancel <id>",
	Short: "Stop a running audit",
	Long: `Stop a queued or running audit and print it. A fetch already under way finishes
and is billed; nothing further is. This cannot be undone. Asks for confirmation
on a terminal; without a terminal you must pass --yes. An audit that already
finished answers 409.`,
	Example: `  spicrawl audit cancel 0190f5c4-2b7a-7e10-8d3f-6a1c9e4b2d70
  spicrawl audit cancel "$id" --yes`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		id := args[0]
		if !auditCancelYes {
			if !batchStdinIsTerminal() {
				return Usagef("refusing to cancel audit %s without confirmation: cancelling cannot be undone; pass --yes", id)
			}
			fmt.Fprintf(stderr, "Cancel audit %s? This cannot be undone. [y/N] ", id)
			line, _ := bufio.NewReader(batchStdin).ReadString('\n')
			if a := strings.ToLower(strings.TrimSpace(line)); a != "y" && a != "yes" {
				return Usagef("aborted: audit %s was not cancelled", id)
			}
		}
		c, err := Client()
		if err != nil {
			return err
		}
		resp, err := c.Do(cmd.Context(), api.Request{Method: http.MethodPost, Path: auditPath(id) + "/cancel"})
		if err != nil {
			return err
		}
		return auditPrint(Printer(), resp, false)
	},
}

var (
	auditListLimit  int
	auditListCursor string
	auditListAll    bool
)

var auditListCmd = &cobra.Command{
	Use:   "list",
	Short: "Your recent audits, newest first (no reports)",
	Example: `  spicrawl audit list --limit 5
  spicrawl audit list --all --json | jq -r '.data[] | select(.status=="running") | .id'`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		c, err := Client()
		if err != nil {
			return err
		}
		p := Printer()
		q := url.Values{}
		if cmd.Flags().Changed("limit") {
			q.Set("limit", strconv.Itoa(auditListLimit))
		}
		cursor := auditListCursor
		var all []json.RawMessage
		var raw []byte
		var next string
		for {
			if cursor != "" {
				q.Set("cursor", cursor)
			}
			resp, err := c.DoWithRetry(cmd.Context(), api.Request{Path: "/v1/audit", Query: q}, 3)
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
			if !auditListAll || next == "" {
				break
			}
			cursor = next
		}
		if p.JSON {
			if !auditListAll {
				return p.RawJSON(raw)
			}
			out := map[string]any{"data": nonNil(all)}
			return p.Value(out)
		}
		if len(all) == 0 {
			p.Info("no audits") // not data: stderr, so stdout stays empty
			return nil
		}
		rows := make([][]string, 0, len(all))
		for _, r := range all {
			var j auditJob
			_ = json.Unmarshal(r, &j)
			rows = append(rows, []string{j.ID, j.Status, j.Preset, strconv.FormatInt(j.Credits, 10), j.CreatedAt, auditClean(j.URL)})
		}
		p.Table([]string{"ID", "STATUS", "PRESET", "CREDITS", "CREATED", "URL"}, rows)
		if next != "" {
			p.Info("more audits: --cursor %s, or --all", next)
		}
		return nil
	},
}

// ---- wait and rendering -------------------------------------------------------

func auditPath(id string) string { return "/v1/audit/" + url.PathEscape(id) }

func auditEndMsg(j auditJob) string {
	msg := fmt.Sprintf("audit %s %s", j.ID, j.Status)
	if j.Error != nil {
		msg += ": " + auditClean(output.PublicText(j.Error.Message))
	}
	return msg
}

// auditPrint prints an audit: the API's body in JSON mode, else the status
// block, with the report when full is set (or always for the wait).
func auditPrint(p *output.Printer, resp *api.Response, full bool) error {
	if p.JSON {
		return p.RawJSON(resp.Body)
	}
	var j auditJob
	if err := resp.Decode(&j); err != nil {
		return err
	}
	auditHuman(p.Out, j, full)
	if !full && j.Status == "completed" {
		p.Info("\nnext: spicrawl audit report %s", j.ID)
	}
	return nil
}

func auditHuman(w io.Writer, j auditJob, full bool) {
	kv := func(k, v string) {
		if v != "" {
			fmt.Fprintf(w, "%-12s %s\n", k, auditClean(v))
		}
	}
	kv("id", j.ID)
	kv("status", j.Status)
	kv("url", j.URL)
	kv("preset", j.Preset)
	kv("region", j.Region)
	kv("credits", strconv.FormatInt(j.Credits, 10)+" used")
	kv("created", j.CreatedAt)
	kv("finished", j.CompletedAt)
	if j.Error != nil {
		kv("error", output.PublicText(j.Error.Code+": "+j.Error.Message))
	}
	if full && j.Report != nil {
		auditReportHuman(w, j.Report)
	}
}

func auditReportHuman(w io.Writer, r *auditReport) {
	s := r.Summary
	fmt.Fprintf(w, "\nfindings     %d high  %d medium  %d low  %d info\n", s.High, s.Medium, s.Low, s.Info)
	for _, sev := range []string{"high", "medium", "low", "info"} {
		first := true
		for _, f := range r.Findings {
			if f.Severity != sev {
				continue
			}
			if first {
				fmt.Fprintf(w, "\n%s\n", strings.ToUpper(sev))
				first = false
			}
			fmt.Fprintf(w, "  %s  %s\n", auditClean(f.Code), auditClean(f.Title))
			if f.Detail != "" {
				fmt.Fprintf(w, "      %s\n", auditClean(f.Detail))
			}
			for _, e := range f.Evidence {
				fmt.Fprintf(w, "      evidence: %s\n", auditClean(e.URL))
			}
		}
	}
	if len(r.Pages) > 0 {
		fmt.Fprintf(w, "\nRequired pages\n")
		for _, pg := range r.Pages {
			fmt.Fprintln(w, strings.TrimRight(fmt.Sprintf("  %-10s %-8s %s", auditClean(pg.Type), auditClean(pg.Status), auditClean(pg.URL)), " "))
		}
	}
	if len(r.Coverage) == 0 {
		fmt.Fprintf(w, "\nCould NOT be checked: none\n")
	} else {
		fmt.Fprintf(w, "\nCould NOT be checked (not the same as clean)\n")
		for _, c := range r.Coverage {
			fmt.Fprintf(w, "  %s  %s: %s\n", auditClean(c.Source), auditClean(c.Status), auditClean(c.Reason))
		}
	}
	if len(r.Socials) > 0 {
		fmt.Fprintf(w, "\nSocial profiles\n")
		for _, sc := range r.Socials {
			back := "does not link back"
			if sc.LinksBack {
				back = "links back"
			}
			line := fmt.Sprintf("  %-10s %-12s %s  (%s, %d posts read", auditClean(sc.Platform), auditClean(sc.Status), auditClean(sc.URL), back, len(sc.Posts))
			if sc.PostsLast30d != nil {
				line += fmt.Sprintf(", %d in the last 30 days", *sc.PostsLast30d)
			}
			fmt.Fprintln(w, line+")")
		}
	}
	if c := r.Changes; c != nil && (len(c.New) > 0 || len(c.Resolved) > 0) {
		fmt.Fprintf(w, "\nSince the previous audit\n")
		if len(c.New) > 0 {
			fmt.Fprintf(w, "  new       %s\n", auditClean(strings.Join(c.New, ", ")))
		}
		if len(c.Resolved) > 0 {
			fmt.Fprintf(w, "  resolved  %s\n", auditClean(strings.Join(c.Resolved, ", ")))
		}
	}
}

// auditPollJob polls GET /v1/audit/{id} every poll until the audit is terminal,
// like crawlPollJob: a 429 waits for Retry-After, transient failures back off
// (five in a row give up), and when timeout (> 0) elapses it returns the last
// audit seen with an ExitError{Code: Pending}.
func auditPollJob(ctx context.Context, c *api.Client, p *output.Printer, id string, poll, timeout time.Duration) ([]byte, error) {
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
	var lastJob auditJob
	failures := 0
	for {
		delay := poll
		resp, err := c.Do(ctx, api.Request{Path: auditPath(id)})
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
			var j auditJob
			if err := resp.Decode(&j); err != nil {
				return last, err
			}
			last, lastJob = resp.Body, j
			prog.show(0, 0, fmt.Sprintf("audit %s: %s  credits %d", j.ID, j.Status, j.Credits))
			if auditTerminal[j.Status] {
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
					"audit %s is still %s after %s; resume with: spicrawl audit status %s --wait", id, status, timeout, id)}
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

func auditWaitAndPrint(cmd *cobra.Command, c *api.Client, p *output.Printer, id string, poll, timeout time.Duration) error {
	start := time.Now()
	raw, werr := auditPollJob(cmd.Context(), c, p, id, poll, timeout)
	if raw == nil {
		return werr
	}
	var j auditJob
	if err := json.Unmarshal(raw, &j); err != nil {
		return fmt.Errorf("decode response: %w", err)
	}
	if p.JSON {
		if err := p.RawJSON(raw); err != nil {
			return err
		}
	} else {
		auditHuman(p.Out, j, true)
	}
	if werr != nil {
		return werr
	}
	parts := []string{"audit " + j.ID, j.Status}
	if j.Credits > 0 {
		parts = append(parts, fmt.Sprintf("%d credits", j.Credits))
	}
	p.UI().Done(j.Status == "completed", append(parts, ui.Elapsed(time.Since(start)))...)
	if j.Status != "completed" {
		return &ExitError{Code: exitcode.Request, Err: errors.New(auditEndMsg(j))}
	}
	return nil
}

func init() {
	s := auditStartCmd.Flags()
	s.StringVar(&auditStartPreset, "preset", "", "compliance, brand or full (default)")
	s.StringVar(&auditStartRegion, "region", "", "IN (also requires shipping and pricing pages) or global (default)")
	s.StringVar(&auditStartLegalName, "legal-name", "", "the business's legal name, compared with the names on the site")
	s.StringVar(&auditStartCategory, "category", "", "what the business says it sells")
	s.StringVar(&auditStartCountry, "country", "", "the business's country")
	s.StringArrayVar(&auditStartProducts, "product", nil, "a product the business says it sells (repeatable)")
	s.StringArrayVar(&auditStartSocials, "social", nil, "a social profile URL to read, at most 5 (repeatable); default: the profiles the site links to")
	s.IntVar(&auditStartMaxPages, "max-pages", 15, "most site pages to fetch, 1-30")
	s.BoolVar(&auditStartScreenshots, "screenshots", false, "capture a screenshot of each page read (kept 72 hours)")
	s.IntVar(&auditStartPostsLimit, "posts-limit", 10, "recent posts to read per social profile, 0-25; 0 reads none")
	s.BoolVar(&auditStartIncludeContent, "include-content", false, "return the text of each found policy page (no extra credits)")
	s.BoolVar(&auditStartWait, "wait", false, "poll until the audit finishes, then print the report")
	s.DurationVar(&auditStartPoll, "poll", 5*time.Second, "with --wait: poll interval")
	s.DurationVar(&auditStartMaxWait, "max-wait", 30*time.Minute, "with --wait: give up after this long (exit 11); 0 = never")

	t := auditStatusCmd.Flags()
	t.BoolVar(&auditStatusWait, "wait", false, "poll until the audit finishes, then print it with its report")
	t.DurationVar(&auditStatusPoll, "poll", 5*time.Second, "with --wait: poll interval")
	t.DurationVar(&auditStatusMaxWait, "max-wait", 30*time.Minute, "with --wait: give up after this long (exit 11); 0 = never")

	l := auditListCmd.Flags()
	l.IntVar(&auditListLimit, "limit", 20, "audits per page, 1-100")
	l.StringVar(&auditListCursor, "cursor", "", "resume from a previous page's next_cursor")
	l.BoolVar(&auditListAll, "all", false, "follow next_cursor to the oldest audit")

	auditCancelCmd.Flags().BoolVarP(&auditCancelYes, "yes", "y", false, "do not ask for confirmation (required without a terminal)")

	auditCmd.AddCommand(auditStartCmd, auditStatusCmd, auditReportCmd, auditCancelCmd, auditListCmd)
	rootCmd.AddCommand(auditCmd)
}
