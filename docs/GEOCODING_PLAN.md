# Distance and remote filter for jobs near Ottawa

## Context

The user wants every job that is (a) on-site or hybrid, in Ontario and within 100 km of Ottawa, or (b) remote, anywhere in Canada. Today's `location: containing` filter is a substring test: `ON` matched "TOWER ONE" in a Malaysian address. End state: the posting filter can test area, distance and remoteness; each event carries `remote` and `distance_km`; `etc/filter-ottawa.yaml` holds the user's rules.

Distances come from GeoNames data embedded in the binary. No network calls or API keys at run time. Evaluation of the alternatives: `local://geocoding-study.md`.

The repo is `~/src/jobs-collector`. **Another session has uncommitted work in this tree** (`internal/workday`, `internal/avature`, `internal/fetch`, and edits to `internal/event/event.go`, `internal/daemon/daemon.go`, `docs/SPEC.md`, `AGENTS.md`, `etc/config.yaml`, `TODO.md`). Re-read those files before editing, change only the lines named here, and never revert or commit its changes.

## Approach

### 1. Embedded gazetteer: new package `internal/geo`

No equivalent exists in the repo. Use the standard library only.

**`internal/geo/gen.go`** (`//go:build ignore`, `package main`), run through `//go:generate go run gen.go` in `geo.go`. It downloads `https://download.geonames.org/export/dump/CA.zip` (member `CA.txt`) and `https://download.geonames.org/export/zip/CA.zip` (member `CA.txt`), then writes `places.tsv.gz` (gzip best compression, no timestamp). Any HTTP status other than 200, missing member or malformed row exits non-zero without replacing the file.

- Place rows: `P<TAB>region<TAB>lat<TAB>lon<TAB>population<TAB>name`, coordinates to 4 decimals.
  - Source columns (0-based): 0 id, 1 name, 2 ASCII name, 3 alternate names (comma-separated), 4 lat, 5 lon, 6 class, 7 code, 10 admin1, 14 population.
  - Keep class `P`; skip codes `PPLH`, `PPLQ`, `PPLW`, `PPLCH`.
  - admin1 to region: 01 AB, 02 BC, 03 MB, 04 NB, 05 NL, 07 NS, 08 ON, 09 PE, 10 QC, 11 SK, 12 YT, 13 NT, 14 NU; skip anything else.
  - Order: all primary names (columns 1 and 2) first, then all alternate names; inside each group by population descending, then id ascending. Skip alternate names containing a rune >= U+0250. Drop exact duplicate (region, name) rows.
- Postal rows: `F<TAB>FSA<TAB>region<TAB>lat<TAB>lon`, sorted by FSA. Source columns: 1 FSA, 4 region, 9 lat, 10 lon.

Run `go generate ./internal/geo` once and commit the output. Expect about 25,000 place names, 1,653 FSAs, and under 600 KB.

**`internal/geo/geo.go`**: `//go:embed places.tsv.gz`, parsed once through `sync.OnceValue`; a corrupt embedded file panics (build defect).

```go
type Point struct{ Lat, Lon float64 }
// Place is a resolved posting location. Empty strings and a nil Point mean unknown.
type Place struct { Country, Region string; Point *Point }
func Distance(a, b Point) float64                  // haversine, km, earth radius 6371
func Resolve(locs []event.Location) []Place         // same length and order as locs
```

Loading: key each place by (region, `normalize(name)`), first row wins. Build a second map from `normalize(name)` to the row with the highest population across regions (ties: earlier row).

`normalize`: lowercase; replace accented Latin letters with base letters (a `strings.NewReplacer` covering àâäáãå ç éèêë íìîï ñ óòôöõ úùûü ýÿ, plus œ to oe and æ to ae) and drop `unicode.Mn` runes; delete parenthesised text; turn each run of characters outside `[a-z0-9]` into one space; trim; replace whole words `st` with `saint` and `ste` with `sainte`.

`Resolve`, for each location:

1. Start with `loc.Country` and `loc.Region`. Split `loc.Text` on `,`, `;`, `:`, `|` and `" - "` and trim into pieces.
2. If the country is unknown, take the last piece longer than 3 characters for which `event.Country` returns a code. (Two-letter pieces are ambiguous: `CA` is also California.)
3. If the region is unknown and the country is unknown or `CA`, take the last piece longer than 3 characters for which `event.Province` returns a code.
4. If the country is still unknown and the region is one of the 13 Canadian codes, the country is `CA`.
5. If the country is still unknown, the region is unknown and the text is a single piece, use the country of the first location in the same posting that has one after steps 1–4. Desjardins lists extra locations as bare city names.
6. If the country is not `CA`, return country and region with no point.
7. Candidate names: `loc.City`, then the pieces from last to first, excluding pieces that are a country or province name. With a known region, look up (region, name). Without one, use the highest-population map and take its region too. First hit supplies the point.
8. Otherwise take an FSA from `loc.PostalCode`, or from the first match of `(?i)\b([A-Z]\d[A-Z]) ?\d[A-Z]\d\b` in the text. A hit supplies the point, and the region if it is unknown. Never override a stated region.

Order matters: postal areas are large in rural Ontario, so they are only the fallback.

`event.Province` is part of the other session's uncommitted `internal/event/event.go`. If it is missing, add it there exactly as: lowercase trimmed province or territory name (including `québec`) to its two-letter code, else nil.

### 2. Event envelope fields

In `internal/event/event.go`, extend `Event` in this order:

```go
type Event struct {
	EventID    string   `json:"event_id"`
	Job        Job      `json:"job"`
	Remote     *string  `json:"remote"`      // "confirmed", "possible" or null
	DistanceKM *float64 `json:"distance_km"` // null when unknown
}
```

Add constants `RemoteConfirmed = "confirmed"` and `RemotePossible = "possible"`.

These go in the envelope, not in `job`: `docs/job.v1.schema.json` is a pinned shared model limited to facts the source states, with `additionalProperties: false`. Leave `Job`, the schema, `work_mode` and `content_hash` unchanged. The consumer (`~/src/jobs-pipeline/internal/event/job.go`, `validateJobEnvelope`) ignores unknown envelope keys, so it needs no change. Events already in the outbox are delivered as stored bytes.

Update the expected string in `TestSealAndMarshal` to end `"extra":{}},"remote":null,"distance_km":null}`; its `content_hash` constant must not change.

### 3. Filter schema (`internal/config/filter.go`)

```go
type FilterConfig struct {
	Origin  *Origin           `json:"origin,omitempty"`
	Include []FilterCondition `json:"include"`
	Exclude []FilterCondition `json:"exclude,omitempty"`
	explicit bool
}
type Origin struct {
	Latitude  *float64 `json:"latitude"`
	Longitude *float64 `json:"longitude"`
}
// FilterCondition gains:
	In       []string `json:"in,omitempty"`        // "CA" or "CA-ON"
	WithinKM *float64 `json:"within_km,omitempty"`
```

Add `FilterFieldRemote = "remote"`. The origin lives in the filter mapping so a hot-reloaded filter file is self-contained. An origin without conditions still counts as an empty filter.

Validation, using the existing `path` prefix style:

| Case | Error |
|---|---|
| `origin` missing a coordinate, or outside ±90 / ±180 | `config: filter.origin must have latitude in [-90, 90] and longitude in [-180, 180]` |
| `in` is present but empty | `<path>.in must be non-empty` |
| `in` entry not matching `^[A-Z]{2}(-[A-Z0-9]{1,3})?$` | `<path>.in[j] must be a country or region code such as CA or CA-ON` |
| `within_km` not above 0 | `<path>.within_km must be > 0` |
| `within_km` without `origin` | `<path>.within_km requires filter.origin` |
| `location` with `containing` and either new key | `<path>: must specify only one of containing or in/within_km` |
| `in` on a field other than `location` or `remote`, or `within_km` on a field other than `location` | `<path>: field "x" does not support in` or `... within_km` |
| `remote` without `one_of`, with an empty `one_of`, or with `containing` | same wording as the `work_mode` cases |
| `remote` value other than `confirmed` or `possible` | `<path>.one_of[j] is not a supported remote value` |

`location` is valid with `in`, `within_km`, or both, and needs no `containing` then. Existing error strings stay as they are.

### 4. Matching (`internal/filter/matcher.go`)

Add:

```go
// Assess returns the event's remote and distance_km values. Nil-safe.
func (m *Matcher) Assess(posting event.Job) (remote *string, distanceKM *float64)
```

Store the origin on the `Matcher` in `New`, including when `matchAll` is set. A nil matcher has no origin but still assesses remoteness.

**Remote**
- `confirmed` when `posting.WorkMode` is `remote`. Workday `remoteType` and Avature `Attendance` already populate it.
- Otherwise `possible` when the title, any location text or the description matches the expression below. This applies even when `work_mode` says on-site or hybrid, and to negated wording such as "not remote": the rule is any mention.
- Otherwise nil.

```
(?i)\bremote(?:ly)?\b|\bwork(?:ing|s)?[\s\x{00A0}-]+(?:from|at)[\s\x{00A0}-]+home\b|\bwork(?:ing)?[\s\x{00A0}-]+from[\s\x{00A0}-]+anywhere\b|\bwfh\b|\bhome[\s\x{00A0}-]based\b|\btele-?work(?:ing|ers?)?\b|\btele-?commut(?:e|es|ing|ers?)\b|télétravail|à distance|travail(?:ler)? (?:à domicile|de la maison)
```

"Home office" is left out because it usually means headquarters. Hybrid alone is not remote.

**Distance**
- 0 when remote is `confirmed` or `possible`.
- Otherwise the distance from the origin to the nearest resolved location, rounded to 0.1 km.
- nil without an origin or a resolved location.

**Conditions**
- `location` with `in`/`within_km`: true when one single location satisfies both parts. Toronto ON plus Gatineau QC must not match "Ontario within 100 km". Compare the real, unrounded distance, never the 0 reported for remote jobs.
- `in`: `CA` compares country; `CA-ON` compares country and region. Unknown never matches.
- `within_km` for a location whose point is unknown: true only in an `include` condition that also has `in`, and that `in` matches. This keeps `Manotick, ON`, which GeoNames lacks. In `exclude`, or without `in`, it is false.
- `remote`: the assessed value is in `one_of` and, when `in` is set, some location matches `in`.

Resolve places and assess remoteness at most once per evaluation, and only when a condition needs them. `ConditionResult.Matcher` is `within_km` when that key is set, otherwise `in` for location areas, and `one_of` for `remote`. Keep `Matches` and `Explain` signatures and their existing behaviour.

### 5. Daemon wiring

- `internal/daemon/filter.go`: add `(*filterReloader).Assess(event.Job) (*string, *float64)`, nil-safe like `Explain`. Passes run on one goroutine, so the matcher cannot change between `Matches` and `Assess`.
- `internal/daemon/daemon.go`, where `event.Event{EventID: eventID, Job: posting}` is built: set `Remote` and `DistanceKM` from `r.filter.Assess(posting)`.
- `internal/daemon/targeted.go`, `logFilterEvaluation`: add `remote` and `distance_km` fields from the same call, so a targeted run explains its decision.

Notification text stays as it is.

### 6. The user's rules: new file `etc/filter-ottawa.yaml`

```yaml
# Jobs near Ottawa. Copy next to the config file as filter.yaml, or point
# filter_file at it.
origin: { latitude: 45.4215, longitude: -75.6972 }

include:
  # On-site and hybrid: in Ontario, within 100 km of downtown Ottawa.
  - { field: location, in: [CA-ON], within_km: 100 }
  # Remote: anywhere in Canada. Drop "possible" to keep only stated remote jobs.
  - { field: remote, one_of: [confirmed, possible], in: [CA] }
```

GeoNames is CC BY 4.0: credit "Place and postal data © GeoNames, CC BY 4.0, modified" in `README.md` and in the `internal/geo` package comment.

## Critical files and anchors

- `internal/filter/matcher.go`: `compileConditions`, `Matches`, `Explain`, `compiledCondition.matches`.
- `internal/config/filter.go`: `validateFilterCondition`; its error strings are pinned by tests.
- `internal/daemon/daemon.go`: the block from `r.explainFilter` to `event.Marshal`.
- `internal/workday/job.go`, `location()`: produces the sparse locations `Resolve` must handle.
- `docs/SPEC.md`, "Event contract" and "Posting filter": authoritative contract text; must describe the new fields and conditions.

## Verification

Tests stay offline. Run `gofmt`, then `go test ./internal/geo ./internal/event ./internal/config ./internal/filter ./internal/daemon ./cmd/...`, then `just check` once.

**New `internal/filter/ottawa_test.go`**: load `../../etc/filter-ottawa.yaml` with `config.LoadFilterFile`, and check `Matches` and `Assess` for each row. Distances ±0.2 km.

| Posting | Match | remote | distance_km |
|---|---|---|---|
| Ottawa, ON, CA | yes | null | 1.1 |
| Casselman, ON, CA | yes | null | 49.4 |
| Cornwall, ON, CA | yes | null | 88.2 |
| Brockville, ON, CA | yes | null | 92.3 |
| Kingston, ON, CA | no | null | 146.2 |
| Toronto, ON, CA | no | null | 352.1 |
| Gatineau, QC, CA | no | null | 6.2 |
| Toronto, ON plus Gatineau, QC | no | null | 6.2 |
| `Vankleel Hill` (source's typo), ON, postal K0B1R0 | yes | null | 74.6 |
| `Vernon`, ON (wrong province), postal V1T2C6 | no | null | 3248.8 |
| Manotick, ON, no postal code | yes | null | null |
| Text `Montréal` with country CA, plus bare text and city `Ottawa` | yes | null | 1.1 |
| Vancouver, BC, `work_mode: remote` | yes | confirmed | 0 |
| Halifax, NS, description "occasional remote work" | yes | possible | 0 |
| Toronto, ON, `work_mode: hybrid`, description "WFH two days" | yes | possible | 0 |
| Montréal, QC, `work_mode: hybrid`, no remote wording | no | null | 164.8 |
| New York, NY, country US, `work_mode: remote` | no | confirmed | 0 |
| Putrajaya, Malaysia, address "IOI CITY TOWER ONE", description "remote" | no | possible | 0 |

Also cover:
- `internal/geo`: accents, `St.` against `Saint`, `London (ON)`, `Canada : Ontario : Toronto`, `7250 Mile End, Montreal, Quebec`, and `San Francisco, CA` not resolving to Canada.
- `internal/config`: one case per row of the validation table, plus the YAML example loading.
- `internal/filter`: an unknown point in `exclude` does not exclude; each remote expression alternative matches; "hybrid" and "home office" alone do not.
- `internal/daemon`: a fake provider returning a Brockville posting, with the Ottawa filter, writes a spool event with `"remote":null` and `distance_km` near 92.3.

**End to end (live, one request to Scotiabank):** write a temp config with `paths.state_dir` and `paths.spool_dir` under a new `mktemp -d`, `delivery: {mode: spool}`, **`notifications: {channels: []}`** (omitting it posts to the public ntfy topic), no `health`, the `polling` and `http` blocks from `etc/config.yaml`, `filter_file` set to `etc/filter-ottawa.yaml`, and only the `scotiabank` source. Take the URL of a current Ottawa posting from `https://jobs.scotiabank.com/search/?q=Ottawa` and run `just run --config <temp config> '<url>'`. Expect `filter_evaluation` with `allowed: true` and one spool file whose `distance_km` is near 1.1, or 0 if its text mentions remote work. Repeat with a Calgary posting that has no remote wording: `allowed: false` and no new spool file.

## Assumptions and contingencies

- "Near Ottawa" is straight-line distance, not driving distance. To change it, edit `within_km` or `origin`; the file is hot-reloaded.
- `possible` is broad by request. At Scotiabank today it adds 56 postings beyond the 28 near Ottawa, and many only mention "remote access" or similar.
- `distance_km` is 0 for `possible` jobs too, so the real distance is not reported for them.
- No hosted geocoder fallback: it would not have changed any match in the measured data.
- A new filter affects only postings the daemon has not seen. To collect jobs already open, the user starts once with a fresh `state_dir` and `polling.backfill_emit: true`. Do not do this on their behalf.
- When a detail fetch fails, the existing fallback record is filtered on listing data alone. RBC's full-pass listing has no location, so such a posting is filtered out. This is current behaviour and stays.
- If GeoNames has updated and an expected distance moves by more than 0.2 km, confirm the town's new coordinates are plausible and update the expected value.
