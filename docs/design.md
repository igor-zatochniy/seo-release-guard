# Design and validation

## Lifecycle

The CLI validates an immutable plan before network access. A case has a stable ID, role, precise request path and expected HTTP outcome. Roles come from the catalog, so loss of structured data cannot hide a product page. Optional sampling selects deterministic role/locale buckets and expands declared relationships.

Two independent collectors visit the same cases. Each collector applies its own rate limit, worker bound and attempt timeout under a shared cancellation context. The response parser emits typed facts rather than storing page bodies. The evaluator compares observations by rule and case, then aggregates a single verdict. Reports are generated from that verdict. No PostgreSQL or background scheduler is needed.

| Artifact | Contents |
|---|---|
| baseline.json, candidate.json | Scoped facts, collection time, plan digest, build, origin and map coverage |
| result.json | Rows with before, expected, actual, decision, classification and supporting evidence |
| report.html | Self-contained searchable evidence with filters and pagination |
| fixes.txt | What to fix, grouped by cause, in the language of the report. Absent when nothing needs attention |
| summary.md | Short Markdown summary |

Use a unique artifact directory per run. Only trust results from the current successful invocation. The plan digest identifies compatible inputs. It does not authenticate externally supplied files.

## Acceptance and limits

The sample catalog uses two products, two locales, two sizes, independent landing pages, navigation, an old redirect and a retired page. The fixture is synthetic. Optional Playwright evidence checks the selected size, price and currency through an adapter, independently from server-rendered metadata. The adapter checks the expected build on the final document and each redirect in its navigation chain. The example does not place orders or test inventory changes.

Each sitemap file is limited to 50 MiB decompressed and 50,000 locations. A run reads at most 64 files and 100 MiB of decoded XML per environment. HTML responses are capped at 4 MiB, tokens at 1 MiB and robots.txt at 512 KiB. The JSON-LD collector has independent depth, object and byte budgets. A local limit can produce incomplete evidence. Review resource budgets before increasing plan sizes. Full reports and compact snapshots are currently held in memory.

The scope is the inventory and the specified sitemaps. The tool does not discover unknown product pages by recursively crawling the storefront. It checks direct redirects to declared targets, not arbitrary external redirect chains. Hreflang is checked in server HTML. Product matching handles a subset of JSON-LD, not all schema formats or rich-result eligibility. Full JavaScript rendering, analytics, Search Console attribution and automatic rollback belong in separate workflows.

## Reproduce the tests

```sh
go test -count=1 ./...
go test -race ./...
go test -coverpkg=./... -coverprofile=coverage.out ./...
go tool cover -func coverage.out
go test ./internal/guard -run '^$' -fuzz FuzzPath -fuzztime 10s
GUARD_LOAD=1 go test ./internal/guard -run TestTenThousandURLs -count=1 -v
node --test integration/ci.test.cjs
```

For PowerShell set `$env:GUARD_LOAD='1'` before the load test. It uses 20,002 loopback requests and checks the last page of a 10,000 URL catalog. This is an isolated correctness test, not a production throughput benchmark.

The browser suite in `e2e/verify.cjs` checks all four exit codes, intended canonical changes, partial fixes, rollbacks, a wrong selected SKU, offline replay, individual case explanations and the report's desktop and mobile controls. The comment tests use a simulated API, including a failed permission check. A real store must supply and verify its own deployment jobs.

## Offline report

The Go binary embeds the report template, styles, SVG artwork, JavaScript and the Latin variable [Inter](https://fontsource.org/fonts/inter) font from `@fontsource-variable/inter` 6.0.1. Ukrainian reports add the Cyrillic subset from 6.0.3. The [SIL Open Font License](../internal/guard/report/Inter-OFL.txt) is also available under **Run details** in each report. Opening the report requires no server, CDN or network connection.

Translations live in `internal/guard/words_uk.go`. A test reads the template, the script and the collectors, so a new phrase without a translation fails the build. `result.json` and `summary.md` use the original values and never depend on the language.

The banner answers three questions in order: what the decision is, what it rests on and what to do next. Its text comes from `Result.Brief` in `internal/guard/brief.go`, which the terminal and `summary.md` also use. It counts one unit, the changes that the contract requires from this release. That is why a release with no new violations can still be blocked at 7 of 8.

A fix group holds one cause with the current and the expected value of each page. Phones show these values before the explanation, and fold the production value when it repeats the candidate. Every state passes axe-core in both themes in `e2e/verify.cjs`.

The HTML view groups blockers and unverified checks first, then prioritizes fixes within each decision. This leaves the original JSON order and release decision intact. The table renders 50 rows at a time. CSV export includes every filtered page, while printing covers the visible page. Treat exported reports as build artifacts because they may contain URLs and observed values.

## Operations

After rollout, repeat the protected checks against the public route. Check every known variant from an independent inventory with an approved request budget. Review Google crawl and canonical selection separately once recrawl evidence is available. A successful technical check cannot promise indexing or traffic outcomes.
