# Spicrawl CLI (`spicrawl`) — design

The command-line client for the Spicrawl web data API, installed as `spicrawl`. It has two readers: a person at a
terminal and an AI agent driving a shell. Where they conflict, the agent wins,
because a person can read JSON and an agent cannot read a spinner.

The wire contract is `openapi.yaml` (at the repo root). Every flag maps to a field there;
never invent a field the API does not accept (the API rejects unknown fields).

## Contract agents rely on

1. **stdout is data only.** Progress, warnings and errors go to stderr.
   Live progress (spinner, colour, the `✓`/`✗` summary line, the error block) is
   the one thing a person gets that an agent does not, so it is gated hard: only
   when stderr is a terminal, and never with `--json`, `-q`, `NO_COLOR`,
   `TERM=dumb` or `CI`. Switched off, the output is the plain text it always was.
   It never prints an engine or browser name; it says what the request asked for
   ("rendering JavaScript"), not which tier the API picked.
   In JSON mode stderr is stricter still: the problem document of a failure and
   nothing else, or empty. `output.Printer.Warn` and `Info` (warnings, "wrote N
   bytes", "more results: --cursor", deprecation notices) write nothing there,
   so `cmd --json 2>err.json; jq . err.json` always parses. The API's
   `warnings` field is still in the JSON on stdout. A command that must tell an
   agent something puts it in its JSON result, not on stderr: `init` ends its
   result array with a `{"kind": "report", connected, skipped, api_key (masked),
   next}` element, the summary a person reads on stderr.
   `internal/cmd/json_stderr_test.go` runs every golden case against this.
   The API's `X-Spicrawl-Notice` header (about the caller's account) is one
   stderr line after the command: never with `--json` or `-q`, and in JSON mode
   only when stderr is a terminal.
   An empty result is not data either: in human mode an empty list
   (`sessions list`, `logs`, `batch list`, `batch results`) prints nothing on
   stdout and its one-line message ("no sessions") on stderr, and `-q`
   silences the message. JSON mode, which is what a pipe gets, prints the
   empty collection on stdout, so `spicrawl sessions list | wc -l` is not 0.
   The same gate (plus `CLICOLOR=0`) covers the grouped, coloured `--help`,
   which is written to stdout and so tests stdout; piped, the help is cobra's own.
   Inside the gate the UI adapts to what the terminal can do (`ui.Caps`): colour
   is a semantic role (accent, success, warn, danger, muted) resolved to the
   16-colour palette, the 256-colour cube or 24-bit colour; glyphs fall back to
   ASCII outside a UTF-8 locale; hyperlinks are OSC 8 only on terminals known to
   have them. Commands never write escape codes themselves, they go through
   `ui.UI` (or `internal/cmd/view.go`), so a new surface gets all of that.
2. **JSON when not a terminal.** `--json` forces it. Human mode prints tables
   or the document itself.
3. **Never prompts without a TTY.** Anything interactive has a flag form.
   Destructive commands take `--yes`.
4. **Stable exit codes** (`spicrawl exit-codes`, `internal/exitcode`; with
   `--json` it prints `[{code, name, meaning}]`). Never renumber, only add.

   | Code | Name | Meaning |
   | ---- | ---- | ------- |
   | 0 | ok | success |
   | 1 | internal | CLI bug, or a transient `ERR::INTERNAL::*` (retryable) |
   | 2 | usage | bad flags or arguments, or an unreadable/malformed config file (the message names it); nothing was sent |
   | 3 | auth | `ERR::AUTH::*`, or no API key configured |
   | 4 | request | `ERR::REQUEST::*`, `ERR::SECURITY::*`, `ERR::EXTRACT::INVALID_RULES` |
   | 5 | limit | `ERR::LIMIT::*` |
   | 6 | upstream | `ERR::UPSTREAM::*`, or a target status outside `--allowed-status` |
   | 7 | proxy | `ERR::PROXY::*` |
   | 8 | engine | `ERR::ENGINE::*`, `ERR::EXTRACT::FAILED`, and `ERR::INTERNAL::UNAVAILABLE` with `retryable: false` (a capability such as `ai_extract` is not available on this deployment) |
   | 9 | session | `ERR::SESSION::*` |
   | 10 | network | the API could not be reached (DNS, refused, TLS, or a timeout before the request was written); nothing was sent, safe to retry |
   | 11 | pending | a `--wait` gave up before the job finished |
   | 12 | timeout | the request was sent but `--timeout` expired (awaiting headers or reading the body); it may have run and been billed, so check `spicrawl logs` before retrying |

   `internal` is reserved for things only a CLI fix or a transient server
   blip explains. A permanent server-side refusal is not one of them. The
   client (`api.Client.Do`) tells 10 from 12 with an `httptrace` hook: a
   timeout after the request headers were written is `*api.TimeoutError`,
   anything earlier is `*api.NetworkError`. `DoWithRetry` retries only
   problems the server marked `retryable` and never a timeout, because a
   retried POST could be billed twice. Commands that report per-item errors
   use `cmd.ExitCode(err)` to stay in step with the process exit code.
5. **Errors are the API's problem document.** In JSON mode a failure writes
   the RFC 7807 body to stderr unchanged, as the only thing on stderr; in
   human mode `error:`, `hint:`, `target status:`, `retryable:` and
   `request id:` lines.
6. **`-` reads stdin.** Commands that take URLs accept `-` for one per line.
7. **Streams are JSONL.** Anything that yields many records supports
   `--jsonl` (one compact JSON object per line) so output can be piped.
8. **Target status is a failure.** A scrape whose target answered non-2xx
   (and not in `--allowed-status`) exits 6; the document is still written to
   stdout, JSON output carries `target_error`, and stderr gets one line.
9. **Secrets are printed once.** `browser url` writes the URL (which carries
   the key) once on stdout, and `webhooks create` and `webhooks rotate-secret`
   write the signing secret once, as a `signing secret` line (JSON: the `secret`
   field); its connection hints on stderr use
   `$SPICRAWL_BROWSER_URL` and are suppressed by `-q`. In human mode a `ws://`
   URL warns on stderr, always, that the key travels unencrypted; in JSON mode
   stderr stays empty and the `url` field shows the scheme.
10. **Engine routing is internal.** A customer sees three rendering tiers,
    `fetch`, `js` and `browser`, and never an engine or browser name. The API
    already reports tiers. `sessions create` and `browser url` take a tier with
    `--engine`; the engine names older CLIs took (which the API still honours)
    are sent as typed, with a deprecation notice on stderr (human mode only)
    that does not repeat them. `scrape` and `batch submit` keep `--engine` and
    the display flag next to it hidden: the API ignores both and says so (`ENGINE_IGNORED`). In human output any
    engine name the API sends is shown as its tier (`output.Tier`,
    `output.PublicText`). JSON and `--jsonl` are the API's data and stay exactly
    as sent. `internal/cmd/engine_names_test.go` locks the help, the human
    output and the embedded skill and specs.

## Configuration

Key and base URL resolve flag > env (`SPICRAWL_API_KEY`, `SPICRAWL_BASE_URL`) >
config file (`spicrawl config path`: `~/.config/spicrawl/config.json` on Linux, `~/Library/Application Support/spicrawl/config.json` on macOS; mode 0600; override with
`SPICRAWL_CONFIG`) > default `https://api.spicrawl.com`.
Every other URL derives from the resolved base URL, so a self-hosted
deployment (e.g. `--base-url https://spicrawl.example.com`) needs no further settings:

| URL | Precedence |
|---|---|
| Docs (`spicrawl docs`) | `$SPICRAWL_DOCS_URL` > `$SPICRAWL_DOCS_HOST/docs` (legacy) > `<base URL origin>/docs` (`https://docs.spicrawl.com` when the base URL is the default `https://api.spicrawl.com`) |
| MCP server (`init`, `mcp install`) | `--mcp-url` > `$SPICRAWL_MCP_URL` > `<base URL origin>/mcp` (`https://mcp.spicrawl.com/mcp` when the base URL is the default `https://api.spicrawl.com`) |
| Agent skill (`init`, `skill install`) | `--skill-url` > `$SPICRAWL_SKILL_URL` > `<docs URL>/skill.md` |

`$SPICRAWL_DOCS_URL` is the docs base URL, `http(s)://host[:port][/path]`, and
pages are appended to it directly: the hosted docs are at the root of
`https://docs.spicrawl.com`, a self-hosted API serves its docs build at its own
`/docs`. `$SPICRAWL_DOCS_HOST`, an origin, keeps its old meaning (the docs at its
`/docs`) and is read only when `$SPICRAWL_DOCS_URL` is unset. The installed
skill's `api.spicrawl.com` / `mcp.spicrawl.com` / `docs.spicrawl.com` links
(and the older `/docs` forms of the docs) are rewritten to the resolved URLs.

## Code layout

```
cmd/spicrawl/main.go  entry point (go install github.com/OfficialSpicrawl/cli/cmd/spicrawl@latest)
internal/api        HTTP client, Problem, DoWithRetry
internal/config     key/base resolution, config file
internal/exitcode   exit codes
internal/output     Printer (JSON/human/JSONL, stderr info and warnings in human mode only)
internal/ui         terminal output: spinner and progress bar, summary line, error block, colour roles, glyphs, width-aware text, capability detection (off unless a terminal)
internal/cmd        one file per command group; each registers in init()
```

Commands use `cmd.Client()`, `cmd.Printer()`, `cmd.Usagef()` and return
errors; `root.go` turns errors into output and exit codes. Never call
`os.Exit` from a command. Use `cmd.Context()` for cancellation.

## Command surface

```
spicrawl login [--api-key KEY] [--base-url URL]   save a key (validates it first)
spicrawl logout                                   remove the saved key
spicrawl auth status                              which key/base URL is in use and from where
spicrawl config get|set|path [key] [value]        base_url, api_key

spicrawl scrape <url|-> [flags]                   POST /v1/scrape
  --format html|markdown|text|json|pdf          response_format
  --render                                      js_render
  --stealth  --impersonate
  --mode auto
  --premium-proxy  --country CC  --proxy URL  --proxy-verify  --sticky-key K
  --session ID
  --wait MS  --wait-for SEL  --wait-for-timeout MS
  --block images,fonts,...
  --header 'Name: value' (repeatable)            custom_headers
  --extract JSON|@file  --ai PROMPT  --ai-schema JSON|@file  --autoparse  --links
  --main-content/--no-main-content  --include SEL  --exclude SEL  --exclude-hidden  --no-parse-pdf
  --actions JSON|@file  --network-capture JSON|@file
  --screenshot  --screenshot-full-page  --screenshot-selector SEL  --screenshot-format F
  --no-cache  --cache-ttl S  --max-cost N  --allowed-status 403  --original-status
  --body JSON|@file     raw request body; flags override its fields
  --method M  --request-body JSON|TEXT  --request-body-file F|-   target body (POST/PUT/PATCH/DELETE; plain fetch)
  -o, --output FILE     write the document (or screenshot) to a file
  --jsonl               one compact JSON line per result (single URL or `-`)
  --concurrency N       with `-`: parallel requests (default 4)
  --retry N             retry retryable errors (default 1 = no retry)
  --meta                human mode: print engine/credits/cache/target status to stderr

spicrawl batch submit <file|-> [batch-accepted scrape flags] [--render-wait MS] [--name N]
                     [--wait] [--poll 5s] [--max-wait 30m]
                                                --render-wait maps to the item's `wait`
spicrawl batch list [--status S] [--limit N]
spicrawl batch get <id>
spicrawl batch results <id> [--status S] [--all] [-o FILE]   JSONL
spicrawl batch content <id> <seq> [-o FILE]                   one item's document
spicrawl batch wait <id> [--max-wait 30m]                     exit 11 when it gives up, 4 if failed/cancelled
spicrawl batch watch <id> [--poll 2s] [--max-wait 30m]        live dashboard on a TTY; else exactly `batch wait`
spicrawl batch cancel <id> [--yes]                           --yes required without a TTY
spicrawl batch retry|close <id>
spicrawl batch append <id> <file|->

spicrawl map <url> [--limit N] [--include P ...] [--exclude P ...] [--sitemap include|skip|only] [--subdomains] [--render]
                                                POST /v1/map; URLs one per line even when piped (the list is the data, like `docs`),
                                                only --json prints the API's answer; truncated/incomplete notes go to stderr
spicrawl crawl start <url> --limit N [--max-depth N] [--include P ...] [--exclude P ...] [--subdomains] [--sitemap S]
                     [--ignore-query] [--max-credits N] [--format F] [--main-content] [--exclude-hidden] [--render] [--mode M]
                     [--wait-for SEL] [--wait-for-timeout MS] [--wait] [--poll 5s] [--max-wait 30m]
spicrawl crawl status <id> [--wait] [--poll 5s] [--max-wait 30m]   exit 11 when it gives up, 4 if failed/cancelled
spicrawl crawl pages <id> [--status S] [--limit N] [--cursor C] [--all]   --all merges the pages in --json
spicrawl crawl cancel <id> [--yes]               --yes required without a TTY
spicrawl crawl list                              the 20 most recent, no pagination
spicrawl audit start <url> [--preset P] [--region R] [--legal-name N] [--category C] [--country CC] [--product P ...]
                     [--social URL ...] [--max-pages N] [--screenshots] [--posts-limit N] [--include-content]
                     [--wait] [--poll 5s] [--max-wait 30m]   only flags that were set are sent
spicrawl audit status <id> [--wait] [--poll 5s] [--max-wait 30m]   exit 11 when it gives up, 4 if failed/cancelled
spicrawl audit report <id>                       counts per severity, findings, pages, "could NOT be checked", socials; no verdict
spicrawl audit cancel <id> [--yes]               --yes required without a TTY
spicrawl audit list [--limit N] [--cursor C] [--all]

spicrawl sessions create [--engine fetch|js|browser] [--ttl S] [--country CC] [--rotate-ip] [--sticky-key K]
spicrawl sessions list | get <id> | context <id> | release <id> | delete <id> [--yes]

spicrawl browser url [--engine browser|js] [--country CC] [--ttl S]
                                                prints the wss:// CDP URL once (stdout)

spicrawl logs [--errors] [--status S] [--limit N] [--all] [--all-projects]
                                                GET /v1/requests (--all-projects: all_projects=true, read scope)
spicrawl logs --watch [--poll 2s] [--errors] [--status S] [--limit N] [--all-projects]
                                                live view: full-screen on a TTY, else plain lines (JSONL with --json)
spicrawl logs get <request-id>
spicrawl usage [--from D] [--to D] [--group-by day]           GET /v1/usage
spicrawl usage summary | reconciliation
spicrawl status                                    /readyz + workers + key check + MCP config that can authenticate; "repairs" for each failed check, exit 1 on any
                                                other failed check

spicrawl init [--client claude|cursor|codex|vscode|all | --all] [--yes] [--api-key K]
                                                detect agent tooling, write MCP config + skill;
                                                --api-key is checked and saved like login, never printed, and written
                                                into the user-level client configs (--use-env=true / --global=false change that);
                                                a key already saved in the config file is written the same way;
                                                JSON: the result array ends with a {"kind":"report"} summary (connected, skipped, api_key, next)
spicrawl mcp install [--client ...] [--print]      add the hosted MCP server to a client config
spicrawl skill install [--client ...] [--print]    write the Spicrawl agent skill (SKILL.md)
spicrawl partner summary | balance                 partner key only (a workspace key gets exit 3)
spicrawl partner usage [--by day|user] [--from D] [--to D] [--limit N] [--sort S] [--offset N]
                                                  --by user splits each charge: free, given, from balance
spicrawl partner users list [--limit N] [--after ID] [--query PREFIX] [--sort id|used] [--offset N] [--all]
spicrawl partner users create <id> [--tier T] [--name TEXT] [--no-key]
                                                  prints the user's API key once (stdout); -q prints the bare key even when piped
spicrawl partner users get <id> | rename <id> <name>|--clear | suspend <id> [--yes] | reactivate <id>
spicrawl partner users tier <id> <tier> | usage <id> [--from D] [--to D]
spicrawl partner users give <id> <credits> [--idempotency-key K] [--yes]
                                                  moves credits from the balance; --yes or a terminal to confirm
spicrawl partner tiers list
spicrawl partner tiers create <name> --requests-per-minute N --concurrency N --free-credits N (--cap N | --no-cap) [--default]
spicrawl partner tiers update <tier> [--requests-per-minute N] [--concurrency N] [--free-credits N] (--cap N | --no-cap) [--rename NAME]
spicrawl partner tiers default <tier> | delete <tier> [--yes]
                                                  <tier> is an id or a name (names match without case)
spicrawl brand <url> [--include identity,logos,colors,...] [--screenshot]
                                                  POST /v1/brand; --json is the API's answer unchanged
spicrawl jobs search [TITLE] [--company C ...] [--workplace remote,hybrid,onsite | --remote] [--region R] [--country CC]
                      [--posted-within 7d] [--first-seen-within 3d] [--platform P,..] [--seniority S,..] [--employment-type T,..]
                      [--skill S,..] [--language L] [--salary-min N --salary-currency C] [--visa-sponsorship] [--posting-id ID]
                      [--status open|closed|any] [--include-description] [--find-contacts] [--limit N] [--cursor C] [--all]
                                                  POST /v1/jobs/search, 2 credits a page; --all merges every page into one --json answer
spicrawl webhooks create <url> [--name N] [--events a,b] [--format json|slack|discord]
                                                  prints the signing secret once (stdout)
spicrawl webhooks list | get <id>
spicrawl webhooks update <id> [--url U] [--name N] [--events a,b] [--format F] [--enable | --disable]
spicrawl webhooks delete <id> [--yes] | test <id> | rotate-secret <id> (prints the new secret once)
spicrawl webhooks deliveries <id> [--limit N]     newest first, 1 to 100
spicrawl monitors create <url> [--name N] [--selector S] [--every 30m|1h|1d|SECONDS] [--webhook ID]
                               [--confirm-checks N] [--js] [--ignore-pattern RE ...]
                               [--site --max-pages N --include P --exclude P --max-credits-per-run N]
spicrawl monitors list | get <id>
spicrawl monitors update <id> [flags as create, minus --site] [--enable | --disable]
spicrawl monitors delete <id> [--yes] | check <id>
spicrawl monitors changes <id> [--limit N] | pages <id> [--limit N] [--cursor C]
spicrawl docs [topic] [--list]                     print raw Markdown (from docs.spicrawl.com); JSON only with --json
spicrawl schema [scrape|batch|session]             print the JSON Schema of a request body
spicrawl exit-codes
spicrawl version
```
