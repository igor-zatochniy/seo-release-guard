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

Inventory paths, path prefixes, links and sitemap locations share one URL representation. Literal UTF-8 path bytes and their percent escapes compare equally, including lowercase hex digits. Encoded separators stay encoded. Two rows for the same normalized URL are rejected. Keep query escaping and parameter order consistent.

Use the stable case ID for references. `redirect` is the target case ID for a 301, 302, 303, 307 or 308. Targets must be listed direct 200s. Retired pages may expect 404 or 410. `group` joins language alternatives for a product or page. `locale` uses language or language-region codes, e.g. `uk` or `uk-UA`. A nonempty `marker` requires a marker rule and an exact `data-seo-page` value. This helps distinguish a storefront from a login or fallback page.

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

Set `sitemaps: [/sitemap.xml]` when using sitemap rules. For a global `clean` check select one stable control URL so the report contains a single result. If your catalog intentionally publishes SKU pages, use explicit membership rules instead of the global SKU prohibition.

Each sitemap `loc` must contain text or CDATA. A nested XML element makes the location invalid, including in a sitemap index. The scanner stops before queuing an invalid child location.

For `product: main`, the checker follows `mainEntity` and `mainEntityOfPage` on the current page and resolves local `@id` references across scripts. Without an explicit relationship, provide a single unambiguous top-level or `@graph` product or product group. Recommendations and list items alone cannot satisfy the rule. For a group, declare `productGroupID` and link the variants through `hasVariant`. Variant cases require their exact SKU.

## Decisions

All critical checks need usable evidence from both environments. An inaccessible production page, a production timeout or a production 5xx withholds approval even when every candidate check passes. An observed 404 on a newly added URL is a usable baseline. If the candidate violates a mandatory rule, the confirmed blocker takes precedence over missing evidence.

- `mode: require` is the default. Every failing critical case blocks, including pre-existing defects.
- `mode: no_regression` blocks newly observed violations and changed failure evidence. An unchanged failure remains a warning. An unavailable comparison may require a retry.
- `mode: observe` reports failures and missing evidence without blocking.
- `severity: critical` is the default. `warning` is advisory. Use `on_unknown: stop` for mandatory evidence. Advisory checks can use `report`.
- Confirmed blockers take priority over incomplete evidence. An invalid build identity takes priority over both. Dependent HTML checks are skipped when HTTP already failed.

Aggregate a batch of confirmed failures by adding `threshold: {count: 5, percent: 2, operator: and}` to a rule. Percent is a whole number from 1 to 100. Use `or` to trigger on either boundary. The denominator is the original matched count. Mandatory unknowns still withhold approval.

Canonical comparisons include every observed HTML and HTTP target in order. A changed second target or a changed external path counts as a regression. Reports use opaque identifiers for unlisted targets and include an evidence suffix when a short description omits details. Copy the entire `Actual` value from the reviewed result when issuing a waiver.

A waiver matches a single rule, case and exact observed string. It cannot turn unknown evidence or a mismatched build into a pass. The end date is inclusive in UTC. Review the ticket, owner, reason and actual evidence in the policy before approval.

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

- Defaults per environment are 4 workers, 2 HTTP requests per second, one retry, a 10-second attempt timeout and a 3-minute shared run deadline. Adjust `--workers`, `--rps`, `--retries`, `--timeout` and `--deadline` to match your infrastructure. Browser traffic is separate.
- Origins are operator inputs. The HTTP client restricts resolved network destinations, never follows redirects automatically and never fetches a canonical target outside the approved plan. `--local` is limited to literal loopback origins. Use an isolated approved ingress for private staging.
- Optional `SEO_GUARD_PRODUCTION_AUTH` and `SEO_GUARD_CANDIDATE_AUTH` contain the complete Authorization header value for their own HTTPS origin. Never pass credentials to an origin supplied by PR code. These headers are not forwarded to the browser.
- `--ambiguous-headers` treats candidate X-Robots-Tag noindex as unattributed when an edge may have injected it. A confirmed HTML noindex is still evaluated. Use a production-equivalent endpoint for release approval.
- For a trusted saved baseline, replace `--production URL` with `--baseline FILE --max-age 6h`. Supply `--baseline-build` to require a particular release. Never take approved snapshots from untrusted branches.
- The CLI permits an omitted build header for local diagnostics if no build IDs are supplied. The release action requires build IDs. Configure the response header at a trusted deployment layer.
