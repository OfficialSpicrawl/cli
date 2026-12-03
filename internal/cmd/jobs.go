package cmd

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/spf13/cobra"
)

var jobsCmd = &cobra.Command{
	Use:   "jobs",
	Short: "Search Spicrawl's index of job postings",
	Long: `Spicrawl keeps an index of open job postings from company job boards and job sites.
"jobs search" reads that index; it does not fetch the boards.`,
	Example: `  spicrawl jobs search "ux designer" --remote --limit 50
  spicrawl jobs search --workplace remote,hybrid --seniority senior --posted-within 7d`,
}

// Allowed values, as the API lists them. The API checks them too; checking here
// names the flag and sends nothing when a value is a typo.
var (
	jobsWorkplaces  = []string{"remote", "hybrid", "onsite"}
	jobsPlatforms   = []string{"greenhouse", "lever", "ashby", "yc", "wellfound", "techtree", "reddit", "workable", "smartrecruiters", "recruitee", "breezy", "pinpoint", "personio", "workday"}
	jobsSeniorities = []string{"intern", "entry", "mid", "senior", "lead", "executive"}
	jobsEmployment  = []string{"full_time", "part_time", "contract", "internship", "temporary"}
	jobsStatuses    = []string{"open", "closed", "any"}
)

var jobsFlags struct {
	title, postingID, postedWithin, firstSeenWithin, region, country string
	language, salaryCurrency, status, cursor                         string
	companies, workplace, platforms, seniority, employment, skills   []string
	remote, visa, description, findContacts, all                     bool
	salaryMin                                                        float64
	limit, maxPages                                                  int
}

// jobsEnum lowercases each value and refuses one the API would not know.
func jobsEnum(flag string, in, allowed []string) ([]string, error) {
	var out []string
	for _, v := range in {
		v = strings.ToLower(strings.TrimSpace(v))
		if v == "" {
			continue
		}
		if !slices.Contains(allowed, v) {
			return nil, Usagef("--%s must be one of %s, not %q", flag, strings.Join(allowed, ", "), v)
		}
		if !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out, nil
}

// jobsBody builds the request from the flags that were set; an empty value is
// left out, as the API does.
func jobsBody(cmd *cobra.Command, args []string) (map[string]any, error) {
	f, fl := cmd.Flags(), &jobsFlags
	body := map[string]any{}
	str := func(key, v string) {
		if v = strings.TrimSpace(v); v != "" {
			body[key] = v
		}
	}
	list := func(key string, in []string) {
		var out []string
		for _, v := range in {
			v = strings.TrimSpace(v)
			if v == "" || slices.ContainsFunc(out, func(o string) bool { return strings.EqualFold(o, v) }) {
				continue
			}
			out = append(out, v)
		}
		if len(out) > 0 {
			body[key] = out
		}
	}

	title := fl.title
	if len(args) == 1 {
		if title != "" {
			return nil, Usagef("give the title once: as the argument or as --title")
		}
		title = args[0]
	}
	str("title", title)
	str("posting_id", fl.postingID)
	str("posted_within", fl.postedWithin)
	str("first_seen_within", fl.firstSeenWithin)
	str("region", fl.region)
	str("country", fl.country)
	str("language", fl.language)
	list("companies", fl.companies)
	list("skills", fl.skills)

	wp := fl.workplace
	if fl.remote {
		wp = append(wp, "remote")
	}
	for _, e := range []struct {
		flag, key string
		in        []string
		allowed   []string
	}{
		{"workplace", "workplace", wp, jobsWorkplaces},
		{"platform", "platforms", fl.platforms, jobsPlatforms},
		{"seniority", "seniority", fl.seniority, jobsSeniorities},
		{"employment-type", "employment_type", fl.employment, jobsEmployment},
	} {
		v, err := jobsEnum(e.flag, e.in, e.allowed)
		if err != nil {
			return nil, err
		}
		if len(v) > 0 {
			body[e.key] = v
		}
	}
	if v, err := jobsEnum("status", []string{fl.status}, jobsStatuses); err != nil {
		return nil, err
	} else if len(v) > 0 { // a blank status is omitted
		body["status"] = v[0]
	}
	if f.Changed("visa-sponsorship") {
		body["visa_sponsorship"] = fl.visa
	}
	if f.Changed("salary-min") {
		if fl.salaryMin <= 0 {
			return nil, Usagef("--salary-min must be above 0")
		}
		body["salary_min"] = fl.salaryMin
	}
	if cur := strings.TrimSpace(fl.salaryCurrency); cur != "" {
		if !f.Changed("salary-min") {
			return nil, Usagef("--salary-currency needs --salary-min")
		}
		body["salary_currency"] = strings.ToUpper(cur)
	}
	if fl.description {
		body["include_description"] = true
	}
	if fl.findContacts {
		body["find_contacts"] = true
	}
	if fl.maxPages < 0 {
		return nil, Usagef("--max-pages must be 0 or more")
	}
	if fl.maxPages > 0 && !fl.all {
		return nil, Usagef("--max-pages only applies with --all")
	}
	if f.Changed("limit") {
		maxN := 50
		if fl.findContacts {
			maxN = 10
		}
		if fl.limit < 1 || fl.limit > maxN {
			return nil, Usagef("--limit must be between 1 and %d", maxN)
		}
		body["limit"] = fl.limit
	}
	str("cursor", fl.cursor)
	return body, nil
}

// jobsPage is the part of a search answer the human view and --all read.
type jobsPage struct {
	Jobs []struct {
		Title     string  `json:"title"`
		Company   string  `json:"company"`
		Location  string  `json:"location"`
		Workplace string  `json:"workplace"`
		PostedAt  *string `json:"posted_at"`
		ApplyURL  string  `json:"apply_url"`
	} `json:"jobs"`
	NextCursor                string  `json:"next_cursor"`
	CreditsUsed               float64 `json:"credits_used"`
	ContactsFound             *int    `json:"contacts_found"`
	MatchesWithoutDateFilters bool    `json:"matches_without_date_filters"`
	CompanyMatches            []struct {
		Company string `json:"company"`
		Matched bool   `json:"matched"`
	} `json:"company_matches"`
}

// jobsMerged is the --all --json answer: the first page's hints, every page's
// jobs, and the credits of all the pages added up. next_cursor is set when pages are left unread (a page failed, or --max-pages stopped).
type jobsMerged struct {
	CompanyMatches            json.RawMessage   `json:"company_matches,omitempty"`
	MatchesWithoutDateFilters json.RawMessage   `json:"matches_without_date_filters,omitempty"`
	Jobs                      []json.RawMessage `json:"jobs"`
	NextCursor                string            `json:"next_cursor,omitempty"`
	CreditsUsed               float64           `json:"credits_used"`
	ContactsFound             *int              `json:"contacts_found,omitempty"`
}

var jobsSearchCmd = &cobra.Command{
	Use:   "search [title]",
	Short: "Search open job postings (POST /v1/jobs/search)",
	Long: `Search Spicrawl's index of job postings, newest first. A search costs 2 credits per call,
whatever --limit is; --find-contacts adds 5 per posting that gets contacts. A workspace
may run a limited number of searches a day (5 by default, resetting at 12:00 AM IST): past
it the API answers 429 and the command exits 5 (limit).

The title takes web-search syntax: words must all match, "quoted phrase" matches a
phrase, -word excludes one. Without a title, pass at least one filter. Array flags take
comma lists or repeats, except --company: repeat it per company. --remote is --workplace remote.

--posted-within and --first-seen-within take 1h to 72h or 1d to 30d. --limit is 1 to 50
(25 by default; 10 at most with --find-contacts). A page that has more results prints
its cursor on stderr: pass it as --cursor, or use --all to read every page (each page
is one search: 2 credits, and one of the daily allowance). --max-pages N stops --all
after N pages (default 0: no cap). If a later page fails, such as on the daily allowance,
--all prints what it read so far, then the error, and exits with its code; the cursor to
resume from is printed (--json: next_cursor).

On a terminal the answer is a table with the credits used under it. --json prints the
API's answer unchanged; with --all it prints one merged answer (every job, the credits
of all pages added up, and next_cursor when pages are left). Postings are third-party data.`,
	Example: `  spicrawl jobs search "ux designer" --remote --limit 50
  spicrawl jobs search --workplace remote,hybrid --seniority senior --skill go --skill postgresql --posted-within 7d
  spicrawl jobs search --company Stripe --company Notion --first-seen-within 3d
  spicrawl jobs search "data engineer" --region Germany --salary-min 80000 --salary-currency EUR --all --json | jq -r '.jobs[].apply_url'`,
	Args: cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		body, err := jobsBody(cmd, args)
		if err != nil {
			return err
		}
		p := Printer()
		var pages []jobsPage
		var raws [][]byte
		var failErr error
		for {
			resp, err := apiCall(cmd, http.MethodPost, "/v1/jobs/search", nil, body)
			var pg jobsPage
			if err == nil {
				err = partnerDecode(resp.Body, &pg)
			}
			if err != nil {
				if len(pages) == 0 {
					return err
				}
				// A later page failed (the daily allowance, say): show what was
				// read, then fail with the error's own exit code.
				failErr = err
				break
			}
			pages, raws = append(pages, pg), append(raws, resp.Body)
			if !jobsFlags.all || pg.NextCursor == "" || pg.NextCursor == body["cursor"] ||
				(jobsFlags.maxPages > 0 && len(pages) >= jobsFlags.maxPages) {
				break
			}
			body["cursor"] = pg.NextCursor
		}

		// Where to resume: the page that failed, or the one --max-pages stopped before.
		resume := pages[len(pages)-1].NextCursor
		if failErr != nil {
			resume, _ = body["cursor"].(string)
		}
		// --all stopped before the end (a failed page, or --max-pages): the cursor
		// is needed to resume, so the table view prints it even with -q. JSON mode
		// carries it as next_cursor and keeps stderr for the problem document.
		early := jobsFlags.all && resume != ""
		if early && !p.JSON {
			fmt.Fprintf(p.Err, "resume with: --cursor %s\n", resume)
		}

		if p.JSON {
			if len(pages) == 1 && failErr == nil {
				return p.RawJSON(raws[0])
			}
			m := jobsMergeAll(raws, pages)
			m.NextCursor = resume
			if err := p.Value(m); err != nil {
				return err
			}
			return failErr
		}

		var rows [][]string
		credits := 0.0
		for _, pg := range pages {
			credits += pg.CreditsUsed
			for _, j := range pg.Jobs {
				posted := ""
				if j.PostedAt != nil && len(*j.PostedAt) >= 10 {
					posted = (*j.PostedAt)[:10]
				}
				rows = append(rows, []string{
					j.Title, j.Company, partnerDash(j.Location), partnerDash(j.Workplace), partnerDash(posted), j.ApplyURL,
				})
			}
		}
		first := pages[0]
		if len(rows) == 0 {
			p.Info("no postings match")
			if first.MatchesWithoutDateFilters {
				p.Info("the company has matching postings outside the date filters: drop --posted-within or --first-seen-within")
			}
		} else {
			viewTable(p, outUI(p), []string{"TITLE", "COMPANY", "LOCATION", "WORKPLACE", "POSTED", "APPLY_URL"}, rows, nil)
		}
		for _, m := range first.CompanyMatches {
			if !m.Matched {
				p.Info("no postings found for company %q", m.Company)
			}
		}
		p.Info("credits used: %s", jobsCredits(credits))
		if resume != "" && !early {
			p.Info("more results: --cursor %s, or --all", resume)
		}
		return failErr
	},
}

func jobsCredits(c float64) string { return fmt.Sprintf("%g", c) }

// jobsMergeAll joins the pages of one --all search. Jobs are kept as the API
// sent them.
func jobsMergeAll(raws [][]byte, pages []jobsPage) jobsMerged {
	m := jobsMerged{Jobs: []json.RawMessage{}}
	var firstFields struct {
		CompanyMatches            json.RawMessage `json:"company_matches"`
		MatchesWithoutDateFilters json.RawMessage `json:"matches_without_date_filters"`
	}
	_ = json.Unmarshal(raws[0], &firstFields)
	m.CompanyMatches, m.MatchesWithoutDateFilters = firstFields.CompanyMatches, firstFields.MatchesWithoutDateFilters
	for i, raw := range raws {
		var pg struct {
			Jobs []json.RawMessage `json:"jobs"`
		}
		_ = json.Unmarshal(raw, &pg)
		m.Jobs = append(m.Jobs, pg.Jobs...)
		m.CreditsUsed += pages[i].CreditsUsed
		if c := pages[i].ContactsFound; c != nil {
			n := *c
			if m.ContactsFound != nil {
				n += *m.ContactsFound
			}
			m.ContactsFound = &n
		}
	}
	return m
}

func init() {
	f := jobsSearchCmd.Flags()
	fl := &jobsFlags
	f.StringVar(&fl.title, "title", "", `job title words: "backend engineer", "staff engineer" in quotes for a phrase, -senior to exclude (or pass it as the argument)`)
	f.StringArrayVar(&fl.companies, "company", nil, "exact company name; any listed one matches (repeat the flag per company: names may contain commas; 25 at most)")
	f.StringVar(&fl.postingID, "posting-id", "", "one posting's id, as a search result gives it (use --status any to include closed ones)")
	f.StringVar(&fl.postedWithin, "posted-within", "", "only postings first seen this recently: 1h to 72h, or 1d to 30d")
	f.StringVar(&fl.firstSeenWithin, "first-seen-within", "", "only postings Spicrawl first indexed this recently: 1h to 72h, or 1d to 30d")
	f.StringVar(&fl.region, "region", "", "a country name or code, or a city")
	f.StringVar(&fl.country, "country", "", "ISO 3166-1 alpha-2 country code, such as DE")
	f.StringSliceVar(&fl.workplace, "workplace", nil, "remote, hybrid, onsite (comma list or repeat)")
	f.BoolVar(&fl.remote, "remote", false, "remote postings only: the same as --workplace remote")
	f.BoolVar(&fl.visa, "visa-sponsorship", false, "only postings known to sponsor a visa (most are unknown)")
	f.StringSliceVar(&fl.platforms, "platform", nil, "greenhouse, lever, ashby, yc, wellfound, techtree, reddit, workable, smartrecruiters, recruitee, breezy, pinpoint, personio, workday (default: all)")
	f.StringSliceVar(&fl.seniority, "seniority", nil, "intern, entry, mid, senior, lead, executive (read from the title; most postings have none)")
	f.StringSliceVar(&fl.employment, "employment-type", nil, "full_time, part_time, contract, internship, temporary")
	f.StringSliceVar(&fl.skills, "skill", nil, "a skill the posting must name; every listed skill must match (comma list or repeat, 10 at most)")
	f.StringVar(&fl.language, "language", "", "ISO 639-1 language of the posting, such as en")
	f.Float64Var(&fl.salaryMin, "salary-min", 0, "least yearly salary (up to 10,000,000); postings without a published salary never match")
	f.StringVar(&fl.salaryCurrency, "salary-currency", "", "ISO 4217 currency of --salary-min (default USD)")
	f.StringVar(&fl.status, "status", "", "open, closed or any (default open)")
	f.BoolVar(&fl.description, "include-description", false, "also return each posting's plain-text description (--json shows it; much larger answers)")
	f.BoolVar(&fl.findContacts, "find-contacts", false, "also look up contacts: 5 credits per posting that gets any, --limit 10 at most, up to 30 s (--json shows them)")
	f.IntVar(&fl.limit, "limit", 0, "postings per page, 1 to 50 (default 25)")
	f.StringVar(&fl.cursor, "cursor", "", "the cursor printed for the previous page")
	f.BoolVar(&fl.all, "all", false, "follow the cursor until every page is read (each page is one search: 2 credits and one of the daily allowance)")
	f.IntVar(&fl.maxPages, "max-pages", 0, "with --all, stop after this many pages (default 0: no cap)")

	jobsCmd.AddCommand(jobsSearchCmd)
	rootCmd.AddCommand(jobsCmd)
}
