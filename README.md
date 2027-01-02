# SEO Release Guard

[![Guard verification](https://github.com/igor-zatochniy/seo-release-guard/actions/workflows/ci.yml/badge.svg)](https://github.com/igor-zatochniy/seo-release-guard/actions/workflows/ci.yml)
![Go 1.26](https://img.shields.io/badge/Go-1.26-007d9c)
[![License MIT](https://img.shields.io/badge/license-MIT-265343)](LICENSE)

**Catch technical SEO regressions before a storefront goes live.** This Go CLI compares production with a preview, tests both against a reviewed catalog and YAML policy, and returns a release decision with URL-level evidence.

A product team needs to fix eight variant canonicals. Seven now point at the right parent. The last variant still points to itself. A regression-only check sees zero new defects. Guard can block the rollout until the eighth fix ships.

![A blocked release. Seven of eight required fixes are done, and the report shows the last canonical as it is now and as it should be](docs/report.png)

[Download](https://github.com/igor-zatochniy/seo-release-guard/releases/latest) · [Start with a new site](#start-with-a-new-site) · [Watch the demo](docs/releases/v1.0.6/demo.gif) · [Run it locally](#run-the-demo) · [Write a policy](docs/policy.md) · [Protect a deployment](docs/github-actions.md) · [Design and tests](docs/design.md)

**Next release, v1.3.0:** the report explains the decision in one sentence, shows the next step for each outcome and copies a ready task for a developer. Build from source to use it today.

**New in v1.2.0:** [a redirect table as input](#when-addresses-change), a list of fixes in every report and [reports in Ukrainian](#reports-in-ukrainian). Snapshots from 1.1.0 still work. Upgrading from an older version? See the [upgrade notes](docs/github-actions.md#upgrading-to-120).

## Run the demo

On Windows x64, download [`seo-guard.exe`](https://github.com/igor-zatochniy/seo-release-guard/releases/latest/download/seo-guard.exe) and double-click it to run the built-in example. When Windows provides a separate interactive console, Guard opens an animated offline report in your default HTML viewer. The example uses two temporary loopback servers and saves reports under `%TEMP%\seo-guard-demo-*`. From a terminal, run `.\seo-guard.exe --help` for commands. The report respects reduced-motion preferences.

Use Go 1.26 or later. The demo starts two temporary storefronts on loopback and uses an embedded inventory. No credentials, database or external shop required.

```sh
go build -trimpath -o seo-guard ./cmd/seo-guard
./seo-guard demo --scenario partial --out out/partial
```

The second command intentionally returns **1**. Open `out/partial/report.html` locally. **Review S100** in the banner leads to the last variant and shows its canonical next to the expected parent. On Windows build with `-o seo-guard.exe` and run `.\seo-guard.exe`.

The report works offline as a single HTML file.

- **The banner** says what the decision rests on, for example *7 of 8 required fixes are done*, and leads to the next step. The verdict stays on screen while you scroll.
- **What to fix** groups the findings by cause and shows each page as it is now and as it should be. **Copy task** hands over the page, both values, the rule and a way to check the fix. The same list is saved as `fixes.txt`.
- **All evidence** holds every check. Press `/` to search for a SKU, or filter by rule, decision, page type and change.
- **Export** saves the filtered checks to CSV, prints the page or copies a summary. The theme follows your system until you switch it.

```sh
./seo-guard demo --scenario fixed --out out/fixed
./seo-guard explain --result out/partial/result.json --case sencha-uk-S100
```

| Scenario | Why it matters | Expected exit |
|---|---|---|
| `unchanged` | All eight variants still have the original defect | 1 |
| `partial` | Seven fixed, one existing issue, no new regressions | 1 |
| `fixed` | Eight intended changes accepted | 0 |
| `rollback` | A new defect after the baseline was fixed | 1 |
| `link257` | A forbidden variant link appears after 256 other links | 1 |
| `incomplete` | One child sitemap cannot be checked | 2 |
| `mixed` | Two deployment IDs appear in one run | 3 |
| `wrong-weight` | Browser selects the wrong variant despite valid metadata | 1 with mandatory browser checks |

The [sample storefront](examples/storefront) uses synthetic pages, prices and identifiers. Its 20 cases include localized products, variants, independent landing pages, navigation, a redirect and a retired URL.

## What Guard checks

- Exact HTTP status and first redirect destination, including expected 301 and 404 cases.
- Server HTML canonical count and target, HTTP Link conflicts, parent identity, language, chains and cycles among observed pages.
- Googlebot path rules, robots meta and scoped X-Robots-Tag directives.
- XML sitemap indexes, gzip, membership and accidental SKU listings. Internal links are checked as the HTML is parsed.
- HTML hreflang clusters, including missing translations and return links.
- Product identity in JSON-LD, including graphs and a supported subset of ProductGroup references.
- Optional Playwright checks for selected SKU, displayed price and currency through a defined markup contract.

The scanner requests a reviewed inventory. Removing a variant from sitemap and navigation cannot silently remove its test. A pass applies to the selected URLs and enabled assertions. It cannot predict what a search engine will index.

## Start with a new site

`init` reads the sitemap and the live pages, then writes the policy and the catalog for you. On Windows, replace `./seo-guard` with `.\seo-guard.exe`.

```sh
./seo-guard init --production https://shop.example --config client/guard.yaml
```

It selects up to 300 pages across page types (`--pages` changes that), opens each one once and saves a contract with four rules: status, canonical, robots.txt and indexing. Pages that the live site does not serve with HTTP 200 are left out and listed. If the live site already breaks a rule somewhere, old defects stay warnings and only new ones block the release. Read the result before the first check and add the pages that matter most.

Staging sites are often closed to crawlers. Declare that, and Guard checks them anyway:

```sh
./seo-guard check --config client/guard.yaml --production https://shop.example \
  --candidate https://staging.shop.example --staging-closed --out client/before
```

After the release, compare the public site with the snapshot of the old one:

```sh
./seo-guard check --config client/guard.yaml --baseline client/before/baseline.json \
  --max-age 720h --candidate https://shop.example --out client/after
```

![Fourteen blockers on a closed staging site, grouped into five causes to fix](docs/releases/v1.3.0/fixes.png)

[How closed staging is judged](docs/policy.md#closed-staging)

### When addresses change

Give `init` the table of old and new addresses that every migration has:

```sh
./seo-guard init --production https://shop.example --config client/guard.yaml --redirects old-new.csv
```

```csv
Old URL,New URL
https://shop.example/blog/firing/,https://shop.example/guides/firing/
/delivery-and-payment/,/delivery/
```

Every row is checked: the old address must answer with a 301 straight to the new one, and the new page must open and be indexable. Use `--redirect-status 308` for platforms such as Next.js. Guard also reads the table critically. Loops, chains, duplicate rows, dead old addresses and pages that the table forgot go to `redirects-review.csv`.

[Accepted tables and how rows are judged](docs/policy.md#redirect-table)

### Reports in Ukrainian

Add `--lang uk` to `check`, `replay`, `demo` or `init`. The report, `fixes.txt` and the review of the redirect table switch to Ukrainian. `result.json`, `summary.md` and exit codes stay the same for automation.

## Check your deployment

Copy the [policy](examples/storefront/guard.yaml) and [catalog](examples/storefront/catalog.csv) together. Replace the example origins, URLs, selectors and identities with your own. Both environments must expose the configured build header on every checked response, including maps, robots.txt and expected redirects or errors.

```sh
./seo-guard validate --config seo/guard.yaml
./seo-guard plan --config seo/guard.yaml
./seo-guard check --config seo/guard.yaml \
  --production https://shop.example --candidate https://preview.example \
  --baseline-build live-27 --build candidate-28 --out out/release-28
```

With the example policy, every category must retain its indexing permissions and every duplicate variant must declare the approved public parent. The release check can accept all eight changed canonicals while blocking a single unchanged one.

| Exit | Verdict | Meaning |
|---:|---|---|
| 0 | PASSED | All mandatory checks passed within the selected scope |
| 1 | BLOCKED | At least one confirmed blocking violation |
| 2 | INCONCLUSIVE | Required evidence missing |
| 3 | ERROR | Invalid inputs, mixed builds or execution failure |

The [composite action](action.yml) and [reusable workflow](.github/workflows/storefront.yml) include reporting, a single updated PR comment for same-repository PRs and an explicit approval tied to a build ID. Connect your deployment job to that approval and protect the branch. See [GitHub Actions setup](docs/github-actions.md).

## Browser checks

The default profile reports eight advisory warnings if browser evidence is absent. Use Node.js 22+ and Playwright to make the selection contract mandatory.

```sh
npm ci --prefix e2e --ignore-scripts
npx --prefix e2e playwright install chromium
./seo-guard demo --scenario wrong-weight --require-ui \
  --browser-script e2e/variants.cjs --out out/browser
```

To use a local browser executable, set `GUARD_CHROME`. The included adapter expects a visible element with `data-selected-sku`, `data-price` and `data-currency`. Adapt it to your own storefront and verify readiness before reading dynamic prices.

## Replay and test

```sh
./seo-guard replay --config examples/storefront/guard.yaml \
  --baseline out/partial/baseline.json --snapshot out/partial/candidate.json \
  --out out/replayed

go vet ./...
go test -race -count=1 ./...
node --test integration/ci.test.cjs
node e2e/verify.cjs ./seo-guard out/e2e
```

Replay requires the same contract, catalog and browser mode. Offline results are diagnostic. The browser suite requires the dependencies above. [Testing details and limits](docs/design.md) include the opt-in 10,000 URL test.

## License and credits

MIT © Igor Zatochniy. Selected network, routing, robots and international SEO code and tests come from my [SEO Auditor](https://github.com/igor-zatochniy/seo-auditor) under MIT. Guard has its own policy evaluator, collectors, storefront and release workflow. [Dependency notices](docs/licenses) accompany the Go binary.
