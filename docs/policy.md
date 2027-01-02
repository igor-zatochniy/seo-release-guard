# Policy and inventory reference

## A small working contract

Save both files in one directory and run `seo-guard validate --config guard.yaml`. Use a reviewed directory on the base branch. The CLI rejects unknown fields, duplicate IDs and paths, missing relationships, contradictory expectations and empty selectors.

```yaml
version: 1
profile: storefront
public_origin: https://shop.example
build_header: X-Release-ID
inventory: catalog.csv
required_cases: 2
required_groups: {parent: 1, variant: 1}
rules:
  - {id: HTTP, check: http}
  - {id: MAIN, check: canonical, roles: [parent], expect: self}
  - {id: SKU, check: canonical, roles: [variant], query_has: [sku], expect: parent}
  - {id: CRAWL, check: robots, expect: allow}
  - {id: OPEN, check: indexing, expect: open}
```

```csv
id,role,path,status,parent,redirect,locale,group,product,sku,price,currency,marker
tea,parent,/tea/,200,,,en,,tea,,,,
tea-S50,variant,/tea/?sku=S50,200,tea,,en,,tea,S50,,,
```

The parent must have status 200, the same product and locale, and no parent of its own. A parent canonical rule requires self, indexing and robots expectations on the target. Each case requires a critical HTTP rule in require mode without aggregation. Every inventory path must be unique and start with one slash. Keep the exact order of query parameters. The loader rejects fragments, duplicate query keys and empty values. The SKU column matches one `sku` value. Public path segments and valid SKU identifiers are visible in reports. Never put sensitive information in them.

Inventory paths, path prefixes, links and sitemap locations share one URL representation. Literal UTF-8 path bytes and their percent escapes compare equally, including lowercase hex digits. The same applies to characters the HTTP client escapes in a path, such as braces and vertical bars. For example, `/p{x}` and `/p%7Bx%7D` identify one request. Encoded separators stay encoded. Two rows for the same normalized URL are rejected. Keep query escaping and parameter order consistent.

Use the stable case ID for references. `redirect` is the target case ID for a 301, 302, 303, 307 or 308. Targets must be listed direct 200s. Retired pages may expect 404 or 410. `group` joins language alternatives for a product or page. `locale` uses language or language-region codes, e.g. `uk` or `uk-UA`. A nonempty `marker` requires a marker rule and an exact `data-seo-page` value. This helps distinguish a storefront from a login or fallback page.

## Draft a contract from the live site

`seo-guard init --production https://shop.example --config client/guard.yaml` writes `guard.yaml` and `catalog.csv` into `client/`.

1. The sitemap comes from `--sitemap`, then from `robots.txt`, then from `/sitemap.xml`, `/sitemap_index.xml` and `/wp-sitemap.xml`.
2. The home page is always included. The rest of `--pages` (300 by default) is shared between categories, products, other pages and blog posts. Pages closer to the root come first, so main sections are not crowded out by filter pages, and a level that does not fit is sampled evenly. The same map gives the same selection. Page types come from sitemap file names, parent folders, pages with other pages below them and product markup.
3. Each selected page is requested once under the robots.txt rules and the same rate limit as a check. The deadline grows with `--pages` unless you set `--deadline`.
4. Pages that do not answer with HTTP 200 stay out of the catalog and are listed with the reason.
5. A rule gets `mode: require` when every live page passes it. Otherwise it gets `mode: no_regression`.

The result describes the site as it is today. It does not know which pages earn money, and it does not add rules for hreflang, sitemaps or product markup. Add those by hand where they matter. `init` never replaces an existing contract without `--force`.

### Redirect table

`--redirects FILE` adds a table of old and new addresses on top of `--pages`, so no row is dropped.

- The file is CSV in UTF-8 with commas, semicolons or tabs. A header, a title line and extra columns are fine. The first two columns with addresses are the old and the new one, unless the header names them the other way round. Save an Excel workbook as CSV first.
- Addresses can be full or start with a slash. `http`, `https` and `www` make no difference.
- The expected code is 301. `--redirect-status` changes it for the whole table, and a column with codes changes it per row. An empty new address with 404 or 410 in that column means a removed page.
- If most new addresses are on another domain, Guard compares paths and reminds you to set `public_origin`.

An old page becomes `moved` and keeps its robots.txt check, because Google has to open an address to follow its redirect. A new page gets the role `new`, or keeps its own role if the live site already serves it. New pages must pass every rule even if the live site has old defects.

Some rows need a person. They are printed and saved to `redirects-review.csv` next to the contract:

| Found in the table | What Guard does |
|---|---|
| A chain, `/a` to `/b` and `/b` to `/c` | Expects one redirect from `/a` to `/c` |
| A loop, a pattern such as `/blog/*`, an address of another site, a missing new address | Leaves the row out |
| One old address with two targets | Uses the first row |
| An old address that the live site does not open | Checks the redirect anyway |
| Several pages that lead to the home page | Checks them anyway |
| Pages without a row in a folder that mostly moves | Expects them at the old address |

Correct the table and run `init` again with `--force`.

### Addresses by hand

When a single address changes, keep both pages in the catalog and update `required_cases`:

```csv
green-matcha,moved,/green/matcha/,301,,matcha,,,,,,,
matcha,product,/matcha/,200,,,,,,,,,
```

Finish editing before the last check of the old site. A saved baseline only works with the contract that produced it.

## Closed staging

Without `--staging-closed` the scanner obeys the candidate's robots.txt, so `Disallow: /` leaves nothing to check. The flag says that the closure is intentional. Guard then requests the selected pages and separates the closure from real defects:

| On staging | Result |
|---|---|
| robots.txt denies the root and every selected page | `robots` checks wait for the live site |
| robots.txt denies only some pages | Ordinary finding |
| noindex on every page, from a meta tag or a header | `indexing` checks wait for the live site |
| noindex on some pages only, or a second source on some pages | Ordinary finding |
| Every absolute canonical, alternate and redirect uses the staging address | Paths are compared and the report says so |
| Staging and public addresses are mixed | Ordinary finding |

Everything else is judged as usual. With no blockers the exit code is 0, `Deferred` in `result.json` counts the checks that wait, and `Verified` stays false, so the GitHub approval job never accepts a closed preview. Always repeat the check on the live site: a robots.txt or noindex that moves to production with the release is exactly what the deferred checks would catch.

Guard refuses the flag for the public origin. For a password-protected preview set `SEO_GUARD_CANDIDATE_AUTH`. A preview on a private network is still unreachable.

## Rule fields

`id` is unique. `roles`, `path_prefix` and `query_has` combine by intersection. No selector means all selected pages. The prefix compares the literal leading portion of the inventory path. Use `min_matches` to reject a plan that would silently cover too few cases. The default minimum is one.

| check | expect | Interpretation |
|---|---|---|
| http | omit | Match status and exact redirect destination from CSV |
| canonical | self, parent | One absolute canonical in the response head, no conflicting HTTP Link |
| robots | allow, deny | Apply Googlebot rules to the escaped path including query |
| indexing | open, noindex | Evaluate general and Googlebot meta and HTTP directives |
| sitemap | present, absent, clean | Membership in the union of maps, or structural/public URL checks and no SKU entries |
| links | no_sku | Inspect internal HTML anchors and area links for SKU destinations |
| hreflang | cluster | Validate expected HTML alternates and return links in the selected group |
| product | main | Match the expected product ID or selected SKU in JSON-LD |
| marker | present | Require the case-specific page marker |
| variant_ui | selected | Match an exact browser SKU, decimal price string and three-character currency |

Set `sitemaps: [/sitemap.xml]` when using sitemap rules. Each normalized root path must be unique. For a global `clean` check select one stable control URL so the report contains a single result. A mandatory `clean` check requires complete coverage in both environments. For example, if production lists a SKU and its index contains a cycle, the candidate cannot establish a fix until the baseline is complete. If your catalog intentionally publishes SKU pages, use explicit membership rules instead of the global SKU prohibition.

Declare `xmlns="http://www.sitemaps.org/schemas/sitemap/0.9"` on the sitemap or index root, or use an equivalent namespace prefix. Each entry requires a single `loc` containing text or CDATA. The scanner validates the complete entry before recording membership or queuing a child sitemap. It rejects unexpected container text, unknown core fields and nested elements in scalar fields. Namespaced extensions such as image metadata are allowed. These structural checks do not validate every optional field against an XSD.

The same origin comparison applies to HTML links and sitemap locations. Mixed-case host names and explicit default ports are accepted. Different schemes, hosts and non-default ports still require an exact match with the configured origin.

Unicode spaces in `href` and `loc` values are significant. For example, an HTML link beginning with `&nbsp;https://` can point to a local path. A trailing non-breaking space changes the URL. Between sitemap entries, only spaces, tabs, carriage returns and line feeds count as XML whitespace.

For `product: main`, the checker follows `mainEntity` and `mainEntityOfPage` on the current page and resolves local `@id` references across scripts. Without an explicit relationship, provide a single unambiguous top-level or `@graph` product or product group. Recommendations and list items alone cannot satisfy the rule. For a group, declare `productGroupID` and link the variants through `hasVariant`. Variant cases require their exact SKU.

An explicit empty `@id` resolves against the document base, including a valid HTML `base` element. An omitted `@id` leaves the node anonymous. Assign distinct identifiers to the page and product when defining both entities.

If a selected product also declares `mainEntityOfPage`, at least one of its page references must match the current page. Contradictory relationships leave the product unverified. A product referenced only through a list entry remains a recommendation even if the wrapper omits `@type`. An empty JSON-LD script counts as malformed JSON.

JSON-LD page and product references normalize HTTP host case, default ports and the empty root path. Paths, queries, non-default ports and fragment identifiers still distinguish graph nodes. Repeated member names within one JSON object make the evidence ambiguous, including keys written with Unicode escapes. A mandatory product check then returns `INCONCLUSIVE` unless another blocker takes precedence.

## Decisions

All critical checks need usable evidence from both environments. An inaccessible production page, a production timeout or a production 5xx withholds approval even when every candidate check passes. An observed 404 on a newly added URL is a usable baseline. If the candidate violates a mandatory rule, the confirmed blocker takes precedence over missing evidence.

- `mode: require` is the default. Every failing critical case blocks, including pre-existing defects.
- `mode: no_regression` blocks newly observed violations and changed failure evidence. An unchanged failure remains a warning. An unavailable comparison may require a retry.
- `mode: observe` reports failures and missing evidence without blocking.
- `severity: critical` is the default. With `severity: warning` a known violation produces a warning. Missing evidence also produces a warning by default. To require evidence from both environments while keeping known failures advisory, set `on_unknown: stop` with `require` or `no_regression`. The loader rejects `stop` with `observe`.
- Confirmed blockers take priority over incomplete evidence. An invalid build identity takes priority over both. Dependent HTML checks are skipped while the HTTP failure blocks deployment. If the HTTP failure is waived, each required HTML check still needs evidence. For example, an exception for a 404 cannot prove that the page has the expected canonical.

Aggregate a batch of confirmed failures by adding `threshold: {count: 5, percent: 2, operator: and}` to a rule. Percent is a whole number from 1 to 100. A blocking `and` rule with a count of five must match at least five cases after sampling and dependency expansion. Use `or` to trigger on either boundary, even if the sample can only reach the percentage. The denominator is the original matched count. Mandatory unknowns still withhold approval.

Canonical comparisons include every observed HTML and HTTP target in order. A changed second target or a changed external path counts as a regression. A top-level SVG or MathML element ends the HTML head, so canonical and alternate links after it do not count as head metadata. The same applies to a non-breaking space in head text. Only HTML whitespace separates `rel` tokens. Content inside a template stays isolated. Page markers match the decoded `data-seo-page` value exactly, including any surrounding spaces.

Reports use opaque identifiers for unlisted targets and include an evidence suffix when a short description omits details. Copy the entire `Actual` value from the reviewed result when issuing a waiver.

- `http` requires a single redirect destination. Multiple `Location` headers fail even if the first one matches. Two destinations with the same masked query string have separate waiver identities.
- `indexing` distinguishes HTML, HTTP and combined `noindex` sources. An exception for a meta tag alone cannot cover a new header. With `--ambiguous-headers` only a confirmed HTML directive can establish candidate `noindex`.
- `sitemap: clean` tracks issues and SKU locations per file, including repeated SKU entries. Reordering locations preserves their identity. A missing file can coexist with a known violation. If a mandatory check has incomplete coverage, a waiver or threshold cannot grant approval. A response without an XML root cannot prove absence. A well-formed empty `urlset` has no members and fails the `clean` check.
- `variant_ui` identifies the browser URL, selected SKU, price and currency together. The adapter compares the URL after browser encoding, including `%27` for an apostrophe in a query. Changing one wrong price to another changes the evidence even if the label stays the same. The adapter checks the configured build ID on main document responses through selection, including redirects and JavaScript navigations. The last document must return HTTP 200. A build mismatch invalidates the build and retains completed response counts.
- `links` resolves anchors and area links against the first document `base` with an `href`, including an empty value. Browser URL parsing handles spaces, line wraps, escaped query keys and semicolons in values. The scanner never fetches these destinations. Reordering links preserves their identity. Reports show one stable example and a digest of the set with its counts.
- `product` compares the mismatched main product ID, SKU, group ID or variant SKUs. Unrelated name and price changes in valid markup do not create a new identity failure. If any scripts contain malformed JSON, the evidence also tracks their contents and counts through a digest. Reordering scripts preserves the evidence. Removing the main product while leaving a broken script in place counts as a regression.
- `hreflang` checks each expected return link even when the other page is outside the rule selector. Conflicting targets for the same return language fail in either order. Repeating an identical target is allowed. Changes to invalid language codes or their destinations also change the evidence. The report retains only a digest of these invalid pairs.

A waiver matches a single rule, case and exact observed string. The ticket, owner, reason and observed value must each contain a non-whitespace character. Changing an observed canonical or alternate URL changes the evidence even if its catalog ID stays the same. Unrelated catalog edits leave the waiver intact. A waiver cannot turn unknown evidence or a mismatched build into a pass. The end date is inclusive in UTC.

```yaml
exceptions:
  - rule: SKU-CAN-01
    case: sencha-uk-S100
    actual: /uk/tea/sencha/?sku=S100
    ticket: SEO-42
    owner: catalog-team
    reason: Scheduled migration of the last pack size
    until: "2026-01-02"
```

## Scope, limits and transport

`required_cases` is the exact size of the supplied inventory before sampling. To run a smaller profile, declare a stable seed, limits per role **and locale**, and pinned controls. Unlisted roles are kept in full. Selected parents, redirect targets and language clusters are added back. Keep the strict acceptance profile separate. Minimum rule matches are enforced after sampling.

```yaml
sampling:
  seed: weekly-17
  per_locale: {product: 50}
  pinned: [top-seller-uk, top-seller-en]
```

- Defaults per environment are 4 workers, 2 HTTP requests per second, one retry, a 10-second attempt timeout and a shared run deadline of 3 minutes, which grows with the catalog. Adjust `--workers`, `--rps`, `--retries`, `--timeout` and `--deadline` to match your infrastructure. Browser traffic is separate.
- The link check budgets 64 MiB per page for URL resolution, counting the base URL and each potentially query-bearing link together. Exceeding this budget leaves the link check unverified. Other checks can still use the page.
- Origins are operator inputs. The HTTP client restricts resolved network destinations, never follows redirects automatically and never fetches a canonical target outside the approved plan. `--local` is limited to literal loopback origins. Use an isolated approved ingress for private staging.
- Optional `SEO_GUARD_PRODUCTION_AUTH` and `SEO_GUARD_CANDIDATE_AUTH` contain the complete Authorization header value for their own HTTPS origin. Never pass credentials to an origin supplied by PR code. These headers are not forwarded to the browser.
- `--ambiguous-headers` treats candidate X-Robots-Tag noindex as unattributed when an edge may have injected it. A confirmed HTML noindex is still evaluated. Use a production-equivalent endpoint for release approval.
- For a trusted saved baseline, replace `--production URL` with `--baseline FILE --max-age 6h`. Supply `--baseline-build` to require a particular release. Never take approved snapshots from untrusted branches.
- Offline `replay` accepts optional `--baseline-build` and `--build` IDs for the production and candidate snapshots respectively. A mismatch returns exit 3. Matching IDs still produce a diagnostic report only.
- The CLI permits an omitted build header for local diagnostics if no build IDs are supplied. The release action requires build IDs. Configure the response header at a trusted deployment layer.
