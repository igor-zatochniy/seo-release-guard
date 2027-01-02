# Protecting a storefront release

The verification workflow in this project tests the checker against synthetic pages. The separate storefront workflow is designed for a shop pipeline. It needs the shop's actual deployment IDs, origins and reviewed policy.

## Upgrading to 1.3.0

Only the presentation changed. Contracts, snapshots, `result.json` and exit codes stay the same. `summary.md` and the terminal output now explain the decision in words, so do not parse them. `fixes.txt` also names the rule to pass and a way to check each fix.

## Upgrading to 1.2.0

Snapshots from 1.1.0 and existing contracts work as they are, and the browser adapter has not changed. `result.json`, `summary.md` and exit codes keep their format.

Two things can look different. A planned redirect or a page that appears on purpose no longer counts as **Fixed**, and `fixes.txt` appears next to the report when something needs attention. It lists page addresses and observed values, so treat it like the report if you upload artifacts.

## Upgrading to 1.1.0

`--staging-closed` is for manual checks of a closed preview. The composite action does not offer it, and a closed preview never counts as a verified build. Let the pipeline reach an open, production-like preview instead.

Update the CLI and `e2e/variants.cjs` together. Capture a fresh baseline and candidate with `check`. Snapshots from 1.0.6 and earlier cannot establish which document supplied the visible SKU or preserve all URL and product evidence. Replaying them with 1.1.0 returns exit 3. Keep their original CLI for historical comparisons.

If the storefront replaces the page with JavaScript, send the configured build header on each main document response through SKU selection. Check the final HTTP status even when the page restores the original address.

Review `on_unknown: stop` on warning rules. Missing evidence now stops the check as requested. Use `on_unknown: report` for fully advisory checks. Remove `on_unknown: stop` from `mode: observe` rules or switch to `mode: require` with `severity: warning` to require evidence.

## Upgrading to 1.0.6

Update the CLI and `e2e/variants.cjs` together. Run a fresh comparison against both origins before using a saved baseline. Version 1.0.6 rejects snapshots from 1.0.5 and earlier with exit code 3. Keep the matching binary for historical replays.

Revalidate sampled policies before deployment. A blocking `and` threshold must be reachable with the selected cases. List each normalized sitemap root once. Review existing canonical and hreflang exceptions against the new report, since the evidence now tracks target URLs across catalog edits.

When `build_header` is configured, every redirect in a browser navigation must carry the expected build ID. A missing or conflicting value invalidates that build, even if the landing page restores the requested URL and displays the correct SKU. Check the deployment header on redirect responses as well as final pages.

Review exceptions for malformed JSON-LD. Each failure now includes a digest of the broken scripts and the product outcome. Renew an exception only after inspecting the new evidence.

## Upgrading to 1.0.5

Version 1.0.5 uses a new plan digest. Run `check` with live production and candidate origins to capture a fresh baseline. A snapshot from 1.0.4 or earlier lacks the new evidence and returns exit 3 with this build. Keep the matching binary with archived snapshots for historical replays.

Review exceptions for redirects, indexing, alternate links, SKU links and sitemap errors. Check the observed values in the new report before renewing exceptions. An HTTP exception for a missing page leaves required HTML checks unverified and returns exit 2 unless another violation blocks deployment.

## Upgrading to 1.0.4

1. Update the checker and `e2e/variants.cjs` together. Pin the reviewed version in your deployment workflow.
2. Run a fresh comparison against both environments. The plan digest changed because earlier snapshots cannot identify individual sitemap and browser mismatches. Replaying them with this version returns exit 3.
3. Review exceptions for redirects, canonical targets, SKU listings and browser checks. A failure may now include an evidence suffix. Only copy a new `Actual` after confirming the specific exception is still justified.

Custom browser adapters still return `selected` or `wrong build` for those outcomes. A mismatch needs `wrong SKU`, `wrong price`, `wrong currency` or `wrong URL` followed by ` [evidence <24 lowercase hex digits>]`. Use the bundled adapter as a reference for identifying the observed path, SKU, price and currency across builds. A bare mismatch label now counts as missing evidence and stops mandatory checks.

## Upgrading to 1.0.2

Update the checker and the reusable workflow together. The decision job requires `EXPECTED_BASELINE_BUILD` from the trusted `baseline-build` input alongside `EXPECTED_BUILD`. It checks both build identities, both verification flags and the number of responses from each environment against the case count. Older summaries cannot authorize a deployment.

Collect a fresh production snapshot after upgrading. Version 1.0.2 changes the plan digest because earlier snapshots lack the complete SKU, product and language evidence. Review existing exceptions against the new `Actual` values before reusing them. Ensure the store's XML sitemaps and indexes declare the standard Sitemap namespace.

## Installation

1. Place a reviewed copy of this repository under `tools/seo-guard` in the store repository without its Git metadata. Copy `.github/workflows/storefront.yml` to the store's own `.github/workflows`. Put the reviewed catalog and policy under `seo/`.
2. Set the same trusted header name in the policy and at the deployment layer. Each checked response must carry the expected build ID. Use unique immutable previews or serialize preview deployment and testing together. Store only trusted public origins in deployment metadata.
3. Call the workflow after the preview is ready. The fragment assumes existing `preview` and `deploy` jobs. Supply an immutable trusted Git SHA via `vars.GUARD_POLICY_SHA`. Keep the checker, policy, exceptions and release workflow subject to owner review.
4. Require the reported `seo-release-guard` decision on the protected branch. Register the actual job name displayed by GitHub for the caller. Add the `merge_group` trigger when using merge queues. Do not skip the required workflow by path.
5. Repeat the check for the final release artifact. The deployment controller must promote only its approved immutable ID. Confirm both the successful job and the exact ID, including on manual promotion paths.

```yaml
# Fragment inside jobs, with an existing preview producer
seo:
  needs: preview
  permissions:
    contents: read
    pull-requests: write
  uses: ./.github/workflows/storefront.yml
  with:
    trusted-ref: ${{ vars.GUARD_POLICY_SHA }}
    production: ${{ vars.STOREFRONT_ORIGIN }}
    candidate: ${{ needs.preview.outputs.origin }}
    baseline-build: ${{ needs.preview.outputs.live_id }}
    build: ${{ needs.preview.outputs.artifact_id }}
    browser: true

deploy:
  needs: [preview, seo]
  if: >-
    github.event_name == 'push' &&
    github.ref == 'refs/heads/main' &&
    needs.seo.result == 'success' &&
    needs.seo.outputs.approved-build != '' &&
    needs.seo.outputs.approved-build == needs.preview.outputs.artifact_id
  environment: production
  runs-on: ubuntu-latest
  steps:
    - uses: actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1
      with:
        persist-credentials: false
    - name: Promote the immutable ID with the shop's existing deployment tool
      env:
        ARTIFACT: ${{ needs.seo.outputs.approved-build }}
      run: ./ops/promote "$ARTIFACT"
```

`./ops/promote` represents the shop's own deployment command. This repository does not carry store credentials or publish a live site. The composite action can also be used directly via `igor-zatochniy/seo-release-guard@<reviewed-full-commit>` from a trusted workflow. Supply the same inputs except `trusted-ref` and check out the policy beforehand. The action expects a Linux runner with Bash and Node 22 or later.

## Review and trust boundaries

- The release decision uses `always()` to inspect dependency outcomes. It rejects failed, skipped and cancelled scans, absent results, incomplete coverage, unverified IDs and code/verdict mismatches. A failed checker can still publish diagnostic artifacts.
- The PR publisher is separate. It uses a bot-owned marker, verifies the current PR head, ignores old attempts and updates one comment. Fork PRs get the job summary and artifacts without a privileged publisher. Never execute a fork's scripts under `pull_request_target`.
- Keep production credentials out of build and comment jobs. Use a trusted CI environment and constrain network egress. Playwright executes site JavaScript, so use disposable runners with no unrelated access. The included adapter supports an unauthenticated first-party test storefront.
- A PR status can protect a merge. It cannot protect deployment paths outside this workflow. Protect the production environment and restrict manual bypasses accordingly.
- Before enabling blocking, test a failed preview, one deliberately bad canonical, a corrected rerun, a stale approval and a missing snapshot. Use a non-production target first. A comment failure is separate from the approval.

## Verification workflow

`ci.yml` runs on push, PR, merge queue and manual dispatch. It checks formatting, module integrity, vet, race tests, the publisher and decision logic, then launches Chromium and verifies the generated report. Synthetic artifacts are kept for seven days.
