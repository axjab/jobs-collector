# PROVIDER_NOTES — jobs-ingress

Historical provider investigation record. Normative adapter behavior lives in
`docs/SPEC.md`; this file records what was observed while probing candidate
sources on 2026-12-31 UTC.

## 2026-12-31 UTC — provider compatibility probes

### RBC probe baseline

The RBC adapter was the first implemented provider. Its probe assumptions are:

- Fast discovery: `POST <base>/widgets` expecting JSON with
  `refineSearch.data.jobs` (Phenom widgets API), with slices/pagination.
- Full discovery: `GET <base>/sitemap_index.xml` expecting `sitemapindex`
  XML, followed by sitemap files.
- Detail: `/ca/en/job/<reqId>/<slug>` pages containing `phApp.ddo` JSON and
  `R-?\d{10}` request IDs.

Those assumptions are RBC-specific; the RBC parser is not a general scraper.

### Scotiabank (`https://jobs.scotiabank.com`)

Observed behavior:

- `POST /widgets` returned HTTP 200 HTML (~44 KiB), not RBC JSON.
- `GET /sitemap_index.xml` returned HTTP 200 `text/xml`, ~25.8 MiB decoded,
  gzip-supported. Despite the path, it is an **RSS 2.0 feed** with the Google
  Base namespace (`xmlns:g="http://base.google.com/ns/1.0"`), not a
  `sitemapindex`. It exceeds the RBC adapter's 10 MiB sitemap cap.
- Feed fields observed: `<link>` (canonical job URL with numeric trailing ID),
  `<title>`, `<guid>`, `g:id`, `g:location`, `g:employer`, `g:job_function`,
  `g:expiration_date`, and `<description>`. Observed items had no `pubDate`.
- SuccessFactors search page:
  `GET https://jobs.scotiabank.com/search/?q=&sortColumn=referencedate&sortDirection=desc&startrow=0`
  returned ~82 KiB and 25 rows sorted by reference date descending; `startrow`
  is the pagination offset. The results table is `table#searchresults`; rows
  contain duplicated desktop/mobile `a.jobTitle-link` links, with
  `td.colDate.hidden-phone > span.jobDate` (“Dec 30, 2026”) and
  `td.colLocation.hidden-phone > span.jobLocation`. Location strings can include
  a comma-separated postal code (for example `Toronto, ON, CA, M5H 1H1`); the
  raw display label is retained and only the first three comma-separated parts
  map to city/region/country.
- Detail pages are same-origin `/job/<slug>/<numeric-id>/` URLs with `<h1>`,
  JobPosting metadata (`meta[itemprop=addressLocality|addressRegion|addressCountry|datePosted|hiringOrganization]`),
  `span[itemprop="description"]` containing nested `<span class="jobdescription">`
  and embedded base64 images, and `a.dialogApplyBtn` for apply URLs.

As implemented, the RBC `Fast` and `Full` passes failed against Scotiabank as
incompatible (HTML instead of `refineSearch` JSON; RSS instead of
`sitemapindex`). The Scotiabank adapter therefore uses its own SuccessFactors
design: bounded one-page HTML search for fast discovery plus streaming RSS feed
reconciliation for full discovery, with 2 MiB search/detail decoded body caps,
a 64 MiB decoded streaming feed cap, detail throttling, and no cross-endpoint
`count_mismatch`.

Configuration snippet:

```json
{
  "id": "scotiabank",
  "type": "scotiabank",
  "options": {
    "base_url": "https://jobs.scotiabank.com"
  }
}
```

This source is intentionally **not** added to `config.example.json`: sources
have no `enabled` flag, so including it there would enable another live site by
default.

Live acceptance on 2026-12-31 UTC (outside unit tests, ephemeral config with
`delivery_mode:"spool"`, `backfill_emit:false`, `notifications:[]`,
`hook_cmd:[]`, fresh state/inbox):

- `just run full <config>`: `full_pass` `discovery:"feed"`, `complete:true`,
  `backfill_done:true`, `jobs:1316`, `invalid_items:0`; baseline seeded with
  zero emitted events and no `sitemap_index_invalid`/anomalies. The same
  invocation's fast pass logged `discovery:"search"`, `pages:1`, `jobs:25`,
  `invalid_items:0`, `new:0`.
- `just run once <config>`: `fast_pass` `discovery:"search"`, `pages:1`,
  `jobs:25`, `invalid_items:0`, `new:0`; no anomalies or `count_mismatch`.
- State contained 1316 `scotiabank:<numeric>` seen IDs (for example
  `scotiabank:594975517`), `backfill_done:true`, zero pending deliveries, and
  the inbox had no event files (no emission burst). No full-inventory detail
  enrichment was triggered.

### Workday candidates (TD, CIBC, BMO)

Probed hosts:

| Provider | Host / path |
| --- | --- |
| TD | `td.wd3.myworkdayjobs.com/TD_Bank_Careers` |
| CIBC | `cibc.wd3.myworkdayjobs.com/search` |
| BMO | `bmo.wd3.myworkdayjobs.com/External` |

Current RBC probes returned HTML/429 for appended `/widgets` (not RBC JSON) and
HTML/429 for appended `/sitemap_index.xml` (not a sitemap index). CIBC and BMO
returned HTTP 200 HTML samples for the appended paths; TD returned HTTP 429.
Both RBC passes failed during investigation for all three hosts.

All three require a Workday adapter investigation. This note does not claim an
unverified CXS tenant, path, or API sketch; no Workday source type is
registered.
