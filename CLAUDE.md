# CLAUDE.md

Guidance for Claude Code when working in this repository.

## Project Overview

**home-finance-planner** — a self-hosted personal/home finance planner.
Users track accounts, transactions, categories, and monthly budgets, and view
a planning dashboard.

- **Frontend:** React 18 + TypeScript + Vite (SPA, served by nginx in production)
- **Backend:** Go 1.26 (stdlib `net/http`, no web framework)
- **Database:** SQLite (single-file, WAL mode, embedded migrations)
- **Deployment:** Docker + docker-compose (frontend nginx proxies `/api` to backend)

## Repository Layout

```
backend/
  cmd/server/            # entrypoint: wiring, graceful shutdown
  internal/
    api/                 # HTTP layer (transport only)
      handlers/          # request decoding / response encoding, DTOs
      middleware/        # logging, recovery, CORS, request ID
      router.go          # route table
    config/              # env-driven configuration
    crypto/              # AES-256-GCM helpers (AI provider API keys at rest)
    domain/              # core entities + domain errors (no dependencies)
    extractor/           # AI receipt extraction (providers, prompt, JSON parsing)
    repository/          # SQLite data access (interfaces + impls), migrations
    service/             # business rules & validation (depends on repository interfaces)
  migrations/            # SQL migration files (embedded, sequential)

frontend/
  src/
    api/                 # typed HTTP client + per-domain API modules
    app/                 # routing, app shell wiring
    components/
      layout/            # AppLayout, Sidebar, Header
      ui/                # reusable presentational primitives (Button, Card, …)
    features/            # feature folders: dashboard, transactions, planning, budgets, bags, goals, accounts, bills, settings
    hooks/               # reusable React hooks
    types/               # shared domain types mirrored from backend DTOs
```

## Architecture Rules (enforced)

- **Layering is one-directional:** `api/handlers → service → repository → db`.
  Handlers never touch `*sql.DB`; services never know about HTTP; repositories
  never know about business rules.
- **`domain` is dependency-free.** No imports of `net/http`, `sql`, or other
  internal packages from `domain`.
- **Dependencies are injected via interfaces.** Services depend on repository
  interfaces defined in `service` (consumer-side), not on concrete types. This
  keeps services unit-testable without SQLite.
- **Money is integer cents (`int64`)** everywhere. Never floats for money.
- **Dates are `time.Time` in Go / ISO-8601 strings on the wire**; budget months
  are `YYYY-MM` strings.
- New tables/columns require a new numbered migration file in
  `backend/migrations/` — never edit an applied migration.

## Commands

Run from the repository root:

| Task | Command |
|---|---|
| Dev backend (go run) | `make dev-backend` |
| Dev frontend (vite) | `make dev-frontend` |
| Full stack in Docker | `make up` / `make down` |
| Backend tests | `make test-backend` |
| Backend lint/vet | `make lint-backend` |
| Frontend typecheck | `make typecheck-frontend` |
| Frontend lint | `make lint-frontend` |
| Rebuild containers | `make build` |

Local dev runs the backend on `:5001` (set `PORT=5001` via `.env`) and Vite on
`:5002`, proxying `/api` to `:5001` (see `frontend/vite.config.ts`). In Docker
the host ports match (API :5001, UI :5002) while container-internal ports stay
fixed: backend `:8080`, nginx `:80`.

## Conventions

### Go
- Package layout is "cmd + internal" — nothing outside `internal` may be
  imported by other repos.
- Errors: repositories return domain errors (`domain.ErrNotFound`,
  `domain.ErrValidationError`) wrapped with `%w`; handlers map them to HTTP
  status codes in one place (`api/handlers` error mapping).
- All handlers use the JSON envelope helpers in `api/handlers/response.go`
  (`respondJSON`, `respondError`) — never write `json.NewEncoder` ad hoc.
- Use `slog` (structured logging) via the request-scoped logger set by
  middleware; don't use the global logger inside handlers.
- Every handler function takes `context.Context` end-to-end for cancellation.

### TypeScript / React
- Strict TypeScript; no `any` (see `tsconfig.json`).
- API access only through modules in `src/api/` — components never call
  `fetch` directly.
- Feature folders own their pages/containers; cross-feature reuse goes in
  `components/ui`.
- Server data types live in `src/types/domain.ts` and must mirror the backend
  DTO field names exactly (snake_case on the wire).

### i18n (react-i18next)
- All UI text goes through `t()`; the supported locales are the closed set
  `en` (default) / `de` / `es`, kept in `src/i18n/core.ts` and mirrored in
  `backend/internal/domain.ValidLocales` (users.locale column defaults to
  'en'; per-user preference, switched in the profile's Language card; the
  login screen is always english — no browser sniffing, which caused stray
  language flips before).
- i18next init keeps `react: { useSuspense: false }` (resources are bundled —
  the default suspense behavior wedged the UI on language changes; with a
  Suspense boundary absent that freezes the app).
- Each feature namespace is one bundle file in `src/i18n/locales/<ns>.ts`
  (shape `{ en, de, es }`) with identical key structure across languages;
  namespace per feature folder, `common` for shared layout/ui primitives.
- Count strings use the `key_one`/`key_other` plural pair in all three
  languages; weekday/month names come from `Intl` via
  `intlLocale(i18n.language)`, never hardcoded English.
- New keys must be added to all three languages — verify with
  `node tools/check-i18n.mjs` (key + placeholder parity check).
- Backend error strings (`err.message`) are intentionally NOT translated.
- Month/day formatting through `lib/date.ts` is already locale-aware.

### Database
- SQLite runs in WAL mode with `busy_timeout` and `foreign_keys=ON`
  (set via DSN pragmas in `repository/db.go`).
- Migrations are embedded (`//go:embed migrations/*.sql`) and applied
  sequentially in one transaction each at startup.

## Environment / Configuration

All configuration is env-driven (`internal/config`):

| Variable | Default | Notes |
|---|---|---|
| `APP_ENV` | `development` | `development` / `production` |
| `PORT` | `8080` | backend listen port (local dev uses 5001 via `.env`) |
| `DB_PATH` | `./data/finance.db` | SQLite file location |
| `BILLS_PATH` | `./data/bills` | uploaded receipt image storage |
| `STORES_PATH` | `./data/stores` | uploaded store logo storage |
| `PRODUCTS_PATH` | `./data/products` | uploaded product photo storage |
| `AVATARS_PATH` | `./data/avatars` | user avatar storage (auth) |
| `CORS_ALLOWED_ORIGINS` | *(empty)* | comma-separated; empty = same-origin only |
| `LOG_LEVEL` | `info` | `debug` / `info` / `warn` / `error` |
| `LOG_FILE` | `./data/server.log` | log append target (records also go to stdout); `none` = stdout only |
| `AI_ENCRYPTION_KEY` | *(empty)* | AES-256-GCM passphrase for AI provider keys; required in production |
| `LLM_TIMEOUT` | `5m` | per-extraction timeout for AI bill scanning (large local vision models need minutes) |
| `LLM_NUM_CTX` | `0` | Ollama context-window override (`options.num_ctx`) for bill reads; `0` = model default — raise it when a local vision model's default window truncates big receipts mid-JSON |
| `FX_TIMEOUT` | `10s` | outbound timeout for the exchange-rates API (Frankfurter/ECB), cached 24h |
| `INSIGHT_THRESHOLD_PCT` | `10` | percent PPU change a product insight must clear; below this is never alerted |

## Current State

Accounts, categories, stores, products, transactions, budgets, the planning
dashboard (daily expenses, budget progress, per-product-category spending), and
AI bill scanning (upload → extract → review → confirm, saved-bill editing,
stats) are implemented. The dashboard opens with a period-independent
**at-a-glance row** (`GET /api/v1/summary/glance`, `SummaryService.Glance`
takes `today` from the handler so the service stays deterministic): net worth
across accounts, current-month cash flow, the burn rate as average daily
expense over the trailing 30 days (today included), and the scan review
backlog as count + total of `bills.status = 'pending'` — reported as
"Receipts to review", not pending obligations: in this app pending bills are
money already spent (real payables wait for the recurring-transactions
schema). **Budgets have two cadences** (migration 0032): `open` envelopes keep
the 0015 open-ended behavior, while `monthly` budgets are fixed caps for the
calendar month they carry (`month` column, YYYY-MM). A lazy rollover closes a
stale open monthly row and opens the successor for the current month with the
same amount (manually closing a monthly row ends its series) — triggered by
`BudgetService.List` and `SummaryService` range reads (`EnsureMonthlyCurrent`).
**Envelope rollover** (migration 0043, `budget_service.go` — carry chain +
rollover; MoneyWiz running balance): monthly rows carry `carry_over` (series
attribute copied at rollover; new monthly rows default ON, pre-0043 rows stay
OFF, envelopes never carry) and `carried_cents` (running balance). The
successor inherits `predecessor.carried + cap − month spend` — deficits carry
cumulatively negative, no floor; the cap is never rebased so the
Jan-vs-Feb immunity survives (closed rows are never rewritten). The carry
spend fold mirrors the dashboard evaluation exactly (month-bucketed category
spend + all-time bill-line links, converted to base currency by
`BudgetService.carryChain` BEFORE the transactional close — no conversion
sources = no carry for that pass, byte-equal legacy). Monthly evaluation
bounds transaction spend to the row's own month (the `CategoryMonthSpend`
bucketing) while explicit bill-line links stay all-time, so historical
comparisons never re-evaluate old months against a changed amount. A bill
(bill-level or per-line `budget_id`) attributes to a monthly row by month:
when the bill's month differs from the attributed row's month (a bill edited
after the lazy rollover closed its row), `resolveBillBudget` in
`bill_service.go` re-points to the same category's row for the bill's month via
`BudgetStore.GetMonthlyForMonth` (no row for that month → refusal with the
month-mismatch named); closed envelopes still refuse ("finished"); a carrying
row's remaining is `amount + carried − month spend` (open rows edit the cap
and the flag; nil `carry_over` in the PUT leaves it untouched). **Envelope
transfers** (migration 0044 `budget_transfers`, roadmap Phase 3 — MoneyWiz
rule 5): `POST /budgets/transfer` moves allowance between two OPEN monthly
rows of the SAME month — the source cap shrinks (`amount_cents > ?` guarded
in the UPDATE, refused below the amount), the target cap grows, and one
auditable reallocation row rides the same transaction (`ApplyTransfer`; the
SQL re-guards closed rows, so a concurrent close refuses the whole move).
`from_budget_id` NULL is the **carried-balance seed** — "a transfer from
nothing": a signed amount rides onto the target row's `carried_cents`
(`ApplySeed`), refused on rollover-off rows (the number would be unread).
`GET /budgets/transfers` lists the audit history with both categories joined;
deleting a budget cascades its audit rows (the caps stay moved). Not bag
allocations — plan-level bookkeeping; no money moves. Frontend: a
"Move money" button on open monthly rows (target select among same-month
open rows; seed checkbox on carrying rows) and the transfers audit table
below the budgets table. Bills link to stores via `store_id`; on confirm/update
the service find-or-creates the store from the (case-insensitive) market name,
while `market_name` stays a denormalized snapshot. Bill items link to products
via `product_id`: on confirm the service find-or-creates the product from the
case-insensitive item name (deposit returns are never linked). Linked
bill/transaction lines are snapshots — they keep the name/unit/category they
were created with; product edits update the `products` row only (the merge
flow is the one exception, rewriting the items it redirects). Renaming a
product to a name that already exists offers a **merge** instead of failing on
the unique name index: `GET /products/{id}/merge-check` returns the matched
product and the plan (bought at different stores → simple confirm; bought at a
shared store → comparison dialog where the user picks which record to keep),
and `POST /products/{id}/merge` redirects the loser's bill items to the keeper
(purchase history — prices included — combines under it) and deletes the loser
row in one transaction. Products cannot
be created or deleted through the API; the two paginated endpoints are
`GET /api/v1/products` (flat list) and `GET /api/v1/products/grouped`
(the products view grouped by generic product family:
`{items, total, limit, offset}` envelope, sort key whitelist). The grouped
listing folds the catalogue in Go on top of one store-aware stats read —
one row per generic name, members embedded with their latest price and last
store (`last_store_name`), products with no family grouped under their raw
name; the name filter and sorting work on the group, the price columns are
family aggregates (average/best of the members' own averages in the family's
most recent purchase currency), and the category filter keeps whole groups
(any member matches). The group-level edit only changes the generic name:
the frontend sends one unchanged-field PUT per member with the new
`generic_name`, which learns it into every member's normalization mapping
(source user) — membership itself is decided by the mappings, never by the
edit. A receipt too long for one photo can be uploaded as **several
files in one scan**: `POST /bills/scan` accepts repeated `image` multipart
parts (1 = unchanged single receipt; 2..`MaxBillScanFiles`=8 = one receipt
split across consecutive parts, merged into ONE bill by the AI read — the
"parts of one receipt" checkbox in the scan UI is purely the grouped-vs-
per-file affordance). Every part is stored in the `bill_scan_files` /
`bill_files` child tables (position 1..n; the `bill_scans`/`bills` single-file
columns stay a denormalized mirror of part 1 for `GET /bills/image/{id}`,
which serves part N via `?part=N`; scans serve the same way at
`GET /bills/scan/{token}/image?part=N` (`BillService.ScanImagePath`, any
pipeline state — the review editor's receipt-preview card opens the photo in
an in-page zoom viewer), the AI payload carries all parts per
family (Ollama `images` array, OpenAI `image_url` parts, Gemini
`inline_data` parts, Anthropic image/document blocks), and
`file_count` (omitted for 1) is exposed on scans and bills. Every uploaded
file — bill receipts and store logos / product photos alike — is **converted
server-side to normalized JPEG** by `internal/imageproc` before anything is
stored or sent to the AI (pure Go, no cgo: HEIC/HEIF via
`gen2brain/heic`'s WASM decoder, multi-page PDF page images via `pdfcpu`,
GIF/TIFF/BMP/PNG/WebP via `golang.org/x/image`): decode → EXIF-orient →
downscale to the preset's max long edge (receipts 2048 px, product photos
1024, store logos 512) → white-composite alpha → JPEG q85; the data folder
holds only the converted result. The sniff wins over declared Content-Type,
a fresh JPEG within 2 MB passing through unconverted, a pixel-budget guard
(40 MP) rejects decompression bombs, and a **scanned PDF becomes one part per
image page** (largest image per page ≤ 8 pages; a raster PDF past the cap is
rejected, never truncated, and expands count toward `MaxBillScanFiles`) —
vector-only PDFs pass through unchanged. The dedup sha256 is computed on the
**original upload bytes before conversion** (all PDF page parts share the
PDF's own hash), so HEIC/GIF/TIFF/BMP uploads dedup like any other and newly
accepted formats (gif/tiff/bmp) error out on decode failure while the
legacy pass-through formats (jpeg/png/webp/heic/heif/pdf) keep falling back
to their original bytes. Store logos and product photos cap at 10 MB of
original upload (conversion does the shrinking) and never accept PDFs.
Receipt uploads are deduplicated by
content: each part's sha256 lives in the child tables (backfilled from the
legacy columns), and re-uploading any part of an existing receipt is a 409
conflict naming the offending part — the same photo twice within one upload
is a 400. An in-progress analysis can be **cancelled**
(`POST /bills/scan/{token}/cancel`, fourth scan status `cancelled` from
migration 0029): the row leaves `analyzing` before the worker's result write
(all result writes are guarded on `status = 'analyzing'`, so a cancelled scan
is never resurrected) and the extraction is truly aborted — the worker
registers a per-scan `context.CancelFunc` the cancel signals, so the model
call stops; the kept photos are re-uploadable (dedup ignores failed AND
cancelled), the request stays deletable (`DELETE /bills/scan/{token}`)
or re-readable (`POST /extract` claims `cancelled` too), and cancelled rows
sweep with the session TTL. A **saved bill can be re-read** (rescan):
`POST /bills/{id}/re-extract` works exactly like a fresh scan — the bill (and
the expense transaction recorded with it) is removed, its stored receipt
parts are handed to a plain scan pipeline row (the files move with it: the
scan owns them once the bill is gone — confirm keeps them as the new bill's
record, discarding deletes them), the default bill connector re-reads them in
the background, and the fresh draft lands in the standard review queue for
confirmation as an entirely new bill (edit view button + dialog; bill list
reloads without it; a superseded rescan of the same receipt drops the stale
pipeline row first so the dedup never blocks the new one). Migration 0042's
`bill_scans.source_bill_id` column is RESERVED and unused — it is kept only
because an earlier rescan design applied it to the dev database and migration
versions are filename-ordered (never re-number). Negative
item prices are allowed for deposit-return lines (`domain.IsDepositReturn`:
`leergut|rückgabe|pfand-?bon|bottle return|deposit return|deposit refund` —
`"Leergut"` alone missed German `"Pfandrückgabe"`), deposit/coupon artifact
lines (`domain.IsDepositArtifact` — `pfand|leergut|pfandbon|rabatt|gutschein`
+ word-bounded `mehrweg/einweg/deposit/bottle deposit/gratis/coupon/voucher/
discount`), and items under a category with `allows_negative` (the seeded
"Deposit & Returns" product family) — the same rule applies to manual
transaction item lines, whose money-back lines also stay unlinked from
products. The extraction normalizes money-back signs: a return line the AI
read as a positive charge is flipped negative at parse time (the prompt-only
"returns are negative" rule failed in the field — a +26.50 Pfandrückgabe once
inflated a 93.80 receipt to 146.80); the review editor then shows the
corrected numbers. **The reviewed line totals are the confirmed truth**: the
confirm payload carries `line_total_cents` and `buildBill` stores what the
user saw (the old recompute-from-`qty×unit−discount` silently rewrote lines
where the printed amount differs — a "Lidl Plus Rabatt −0,60" coupon filed
with unit price 0.00 erased 0.60 between editor and registered bill); the
recompute is only the fallback for payloads omitting the field. Coupon
artifact lines never find-or-create products (one did — "Lidl Plus Rabatt"
— before the artifact predicate covered rabatt/coupon markers). **Deposit-artifact lines are never products**: the
shared `domain.IsDepositArtifact` predicate (regex over `pfand`/`leergut`
unanchored and `mehrweg`/`einweg`/`deposit`/`gratis` word-bounded — glued
compounds like "Einwegpfand" match, "Einwegkamera"/"Gratissauce" don't) guards
every confirm path, so deposit charges (Pfand, Mehrweg, Einweg, "Bottle
deposit") and bare "Gratis" markers keep their real money in the bill or
transaction (charge positive under "Deposit & Returns", a Gratis line's
product belongs at price 0 per the prompts) but never link to a product or
enter the `product_name_mappings` memory on future confirms — existing data
is deliberately left untouched (no cleanup job; user decision), and migration
0030 refreshed the `bill_extraction` and `product_normalization` prompt seeds
(byte-guarded, custom prompts survive) to ask the AI for the same behavior.
The bill total is the sum of the line
totals **minus the bill-level global discount** (`discount_cents`, the
receipt-wide rebate printed after the article lines, e.g. "10% Rabatt" —
per-line discounts are already inside the lines), so discounted receipts
reconcile with their printed amount; VAT stays informational (already included
in the prices). At extraction the line total comes from what the AI read for
the line (its printed amount, with `qty×unit−discount` only as the fallback
when the receipt prints none); at confirm the reviewed line totals are honored
as-is (see the rescan/negative-prices paragraph). In the review editor, only the deposit/refund **unit
price** carries a ± sign-flip button (phone decimal keypads have no minus
key) — discounts are positive by nature and never get one. The per-item
Category sits with the product name fields (it is what marks a line "Deposit
& Returns" and thereby allows the negative), and the Article field is a
product autocomplete: typing suggests catalogue products, picking one fills
the standardized/generic name, brand, measure and category (never the
prices, which come from the receipt), free entry is find-or-created on
confirm, and leaving a freely typed name looks up the name-mapping memory to
fill empty standardized/generic names and an unset category (deposit/return
lines are never looked up). The **purchase cart** keeps its items client-side only
(React Context + `localStorage` under `hfp.cart.v1`); confirming it starts a
persisted **offer search** (`offer_searches` table, token-polling pipeline like
bill scans): the connector flagged **default for web search** is asked for
current prices of the cart products in the user's local markets. AI connectors
carry per-purpose defaults — `default_for_bills` (bill reads) and
`default_for_search` (offer searches), stored on the `ai_providers` settings
row; a purpose with no flagged connector falls back to any configured one, and
legacy single `is_default` lists map onto both flags until the next save.
Connector families with native web search
(Gemini `google_search`, Anthropic `web_search`, OpenAI Responses API `web_search`,
and the `ollama_web_search` connector type — key-required — whose backend runs
Ollama's client-side `web_search`/`web_fetch` tool loop against ollama.com)
get the search tool attached; plain `ollama`/`openai_compatible` are prompted
only and any failure there becomes an actionable "configure a connector with
web search" error. The search scope is chosen in a pre-search options panel:
pinned stores (one offer entry per pinned market per product, otherwise any
local market) and a name match — `strict` (exact product names, the default)
or `loose` (include similar names/varieties, e.g. avocado → Hass, XL,
ready-to-eat, with each offer naming the variety actually sold). The scope
rides in `offer_searches.request_json` (`OfferSearchRequest` snapshot with a
legacy bare-array fallback decode), so retries reuse it. When stores are
pinned, stores without the product or without online prices are discriminated
with explicit rows: `availability` is `available` (priced, the default for
legacy rows) / `not_available` / `not_published` (priceless, muted in the UI,
never flagged best/worst). The normalized result is stored as JSON and rendered per product with
backend-computed `best_price` (green) / `worst_price` (red) flags per product and
currency; only failed searches are TTL-swept (done rows are the kept record).
The **AI prompts are database-driven**: the `ai_prompts` table (key, name,
description, content) holds the instruction texts, resolved by key —
`bill_extraction` (every receipt read; its `{{categories}}` placeholder is
expanded at run time from the live product-kind categories, so the taxonomy
in the prompt can no longer drift from the `categories` table) and
`offer_search` (the search head; product lines, scope and name-match mode are
appended in code). They are managed from `/settings/prompts` (full CRUD,
"reset to default" via the `default_content`/`uses_default` view fields), with
the built-in fallbacks in `internal/service/prompt_defaults.go` — an empty or
deleted row never breaks a process. Prompt keys are immutable after create
(processes resolve by key); the migration seed and the Go fallbacks are guarded
byte-identical by a repository seed-sync test. **Product name normalization**
keeps every raw product text untouched — product rows and bill lines keep
exactly what the receipt printed — and maps raw texts to standardized,
human-readable names plus a generic product family through the
`product_name_mappings` memory (raw_name UNIQUE NOCASE → standard_name +
generic_name + category, source `ai`/`user`/`manual`;
several raw texts may share one standard name). The `generic_name` is the
broader family across brands and sizes ("Potato Minions 450g" → "Frozen
Shaped Potatoes"); empty means "no broader family known" — it never falls
back to the raw text. Both AI prompt texts ask for the two names **always in
English**, regardless of the receipt/input language. The `bill_extraction`
prompt asks for a per-item `standard_name` and `generic_name` in the same
extraction call (`ParseBillJSON` falls back to the raw name only for the
standard name, keeping custom prompts working);
on extraction the memory wins (mapped raw texts reuse their remembered name,
family and category — a blank remembered family keeps the fresh suggestion —
and unmapped ones record the AI suggestion as `ai`), and
confirm/update learn real per-line edits permanently (upsert as `user`) —
deposit/return lines are never normalized or remembered. Manual purchases look
the memory up per typed line (category filled only when unset — explicit >
mapped > the transaction's main category, with that transaction-level default
never learned into the memory — typed name never rewritten; unknown names
record identity mappings as `manual`). Product resolution on both bill confirm
and manual saves is **mapping-first**: the memory's `product_id` link is
consulted before find-or-create by raw name, so a printed/typed name whose
standard form differs joins the mapped product's purchase history instead of
duplicating it (a stale link falls through and gets re-pointed by the save).
Blank manual `unit`/`unit_value` inherit the linked product's descriptors;
entered-but-unsanitary values stay the sanitized "unknown". A manual expense
with an open `account_id` records on the first listed account (error only when
no accounts exist). Product
edits learn the mapping too (`standard_name`/`generic_name` on
`PUT /products/{id}`, source
`user`): untouched saves write nothing, renames carry a mapped decision to
the new raw name (an unmapped rename stays open for AI suggestions), a
cleared field records identity, and an untouched `generic_name` is carried
through rather than wiped. The
standardized and generic names are exposed read-only (`standard_name`,
`generic_name`) on bill items,
transaction items and products via LEFT JOIN on the raw name. The frontend
uses `GET /products/normalize?name=` for the blur lookup; the user-triggered
backfill job (`POST /products/normalization/run`, status on
`GET /products/normalization`, single-row `product_normalization_jobs`) sends
product names with no mapping — or a mapping with no recorded family — to the
`default_for_bills` connector in batches of 40
under the `product_normalization` prompt key (a batch that outlives the
per-call `LLM_TIMEOUT` — slow local models — is deferred, not retried
immediately: the model server keeps generating the abandoned request, so an
instant retry of any size queues behind it and times out too — its names are
re-asked at the halved size once the rest of the run has drained the queue,
a timeout on a single-name batch fails the run with actionable advice, and
the working batch size is remembered for the process); for
existing mappings it only gap-fills the family, preserving the reviewed
standard name/category/source —
products are never modified,
names the AI skips are asked once per run, a failed batch no longer kills the
run (the job drains the rest and ends failed with its progress kept — re-run
retries the failed batch's names), and a job interrupted by a restart
is marked failed at boot and can simply be run again. **Unit prices** compute
per canonical unit from the printed size magnitude `unit_value` (REAL,
nullable — "500" for a "500ml" bottle, the number without its unit text,
migration 0027; older rows keep NULL and there is no backfill): the
`bill_extraction` schema asks the AI for it alongside `unit`, confirms seed
it onto new products and learn it into existing ones whose magnitude is
still unknown (a decided value is never overwritten; lines under 0/blank are
"unknown"), manual transaction lines carry it through the same learn flow,
and product edits are three-state (omitted = untouched, ≤ 0 = cleared,
> 0 = set) so untouched saves never erase learned magnitudes. The per-item
analytics price (g/ml ×1000 → kg/l) prefers `unit_price_cents / unit_value`
when the magnitude is known and falls back to the raw printed-unit formula
otherwise, the details modal shows "price per unit" from the average price ÷
magnitude, and `product_name_mappings` gained an opportunistic `product_id`
convenience link (FK `ON DELETE SET NULL`, backfilled where the raw text
NOCASE-matches a product name; all mapping lookups stay name-based).
**Background jobs** run through the River job queue
(`riverqueue.com/river` v0.48 with the `riversqlite` driver over the same
SQLite file): `internal/jobs/manager.go` owns a dedicated
single-connection pool (`_txlock=immediate` in the DSN) plus the queue's own
`rivermigrate` schema, `river.NewClient` with a 2-worker default queue, a
**disabled `JobTimeout`** (`-1`: River's built-in 1-minute default cancels a
job's context after 60s — on data-heavy installs the backfill's AI batch was
still generating when it fired and every retry died with "context deadline
exceeded"; workers bound their own per-call AI budgets with `LLM_TIMEOUT`, and
shutdown still cancels jobs via `StopAndCancel`) and a
**LLM-aware retry policy** — the first retry waits 2× `LLM_TIMEOUT` (floor
30s, doubling per attempt, capped 24h) so a retry never lands while a slow
local model is still generating the abandoned call, the lesson the
normalization job's instant-retry timeouts taught. Boot wiring lives in
`cmd/server/main.go` (`startJobs`): a failing queue only logs and boots
without jobs; shutdown drains with `Stop` then hard-cancels with
`StopAndCancel`. The **one-time unit-value backfill job**
(`internal/jobs/unit_value.go`, kind `unit_value_backfill`) fills migration
0027's `unit_value` columns: boot enqueues it (unless the
`unit_value_backfill_done` settings marker exists) and the worker parses the
printed size out of every stored raw name in passes (product names first,
bill/transaction lines copy their linked product's magnitude or parse their
own name last), then asks the `default_for_bills` connector — via the
`unit_value_backfill` prompt key (migration 0028 + `prompt_defaults.go`
fallback) — for the rows neither parser could resolve, in batches of 20
under a per-call `LLM_TIMEOUT` with an asked-set so unresolvable names never
spin the pass. Deposit/Leergut rows (allows_negative category or name) are
excluded in SQL, every write is guarded by `unit_value IS NULL` (retried runs
only work on the remainder, magnitudes never overwrite decided ones), a unit
is adopted only into an empty one (same dimension only), decimal commas and
German thousands dots ("1.000 g" → 1000, volumes stay decimal) are parsed
right-to-left with cl/dl scaled into ml, and success always writes the
completion marker even when rows stay unknown (an unreachable name is not an
error; a failing AI call is — River retries with the backoff). The
normalization-gap job (gpt above) stays on its in-process hand-rolled runner
for now and will be migrated onto River later. The queue is manageable through
the **River web UI embedded at `/riverui`** (OSS `riverqueue.com/riverui`
compiled into the backend binary — no extra process, no auth, the same
LAN-host posture as the API; retry/cancel/delete and job details live there):
reachable directly on the backend port and proxied through nginx in
`frontend/nginx.conf` (dev vite proxies `/riverui` too). Cross-links:
the sidebar's "Job queue" entry is a plain anchor (River lives outside the
SPA router), and `backend/internal/api/middleware/riverui_banner.go` injects
a "← Back to planner" pill into River's SPA-shell `text/html` response
(buffered only for browser-navigations whose Accept asks for text/html;
Content-Length is deleted before WriteHeader or the longer body truncates).
**Product insights** are **deferred intelligence on price-per-unit** (migration
0031): when a purchase is saved (`BillService.Confirm`/`Update`, or a manual
transaction create/update with linked product lines), the service enqueues one
River payload (`bill_ppu_analysis` / `transaction_ppu_analysis`, main.go's
`riverPurchaseAnalyzer` adapter — fire-and-forget: a disabled queue only drops
the enqueue, never the save, which the UI acknowledges with the scan page's
"analyzing in the background" hint). The worker (`internal/jobs/insight.go`,
shared `insightEngine` for both kinds) re-derives per canonical unit the PPU of
the just-saved line (unit_price_cents / unit_value, g→per-kg, ml→per-l — the
analytics read's folding; deposit artifacts, sizeless lines and unknown units
are skipped) and evaluates three deterministic triggers: **shrinkflation**
(unit_value dropped ≥5% while the unit price stayed within ±2% — suppresses
the redundant creep story for the same line), **price creep** (PPU rose in
each of the last 3 transitions with a cumulative rise ≥
`INSIGHT_THRESHOLD_PCT`), and **bulk buy** (one `generic_name` family read via
the normalization mappings: the usual smaller size — most purchases in the
family — clears `INSIGHT_THRESHOLD_PCT` above the average PPU of a distinct
size ≥1.2× larger, and the current purchase is that usual small one; scalable
kg/l sizes only; history rows in other currencies never mix in). Findings are
persisted into `product_insights` always — `source='auto'` with the
deterministic wording (facts snapshot in `data_json`), upgraded in place to
`source='ai'` when a phrasing call through the `default_for_bills` connector
and the `product_insights` prompt key answers. A kind+product pair nudged in
the last 14 days is suppressed by the cooldown check. The queue builds in
main.go BEFORE the services (hooks wrap it) and starts right after; River's
LLM-aware retry backoff covers transient failures. The API exposes
`GET /api/v1/insights` (?unseen=true, ?limit=) and
`POST /api/v1/insights/{id}/dismiss`; the dashboard's "Purchase insights" card
(frontend `InsightsCard`) lists the unread rows with kind badges and a dismiss
button, hidden entirely when none are unread. **Category spend anomalies**
(migration 0036) ride the same pipeline as a third River kind
(`transaction_category_analysis`, `internal/jobs/category_anomaly.go`): saving a
manual expense transaction with a category enqueues a check of that category's
month spend against the mean of the prior 3 non-zero months — an in-progress
month through today, prior months through the same day-of-month; a completed
month compares full spans on both sides. The deterministic trigger
(≥ `ANOMALY_RISE_PCT` percent above a baseline of ≥ 2 months with spend that
itself clears `ANOMALY_MIN_BASELINE_CENTS`; zero months never deflate it)
persists a `category_spike` finding with
`category_id`/`category_name`/month facts (cooldown 14d keyed kind+category+**month**
via `json_extract(data_json,'$.month')`, so backfilled months report
independently), AI-phrased through the DB-prompt `category_anomaly` with the
auto wording as fallback. The category basis is manual expense transactions
only — bills attribute via budget/bag links, never categories, so scanned
receipts cannot spike-flag (same basis as `CategoryMonthSpend`).
When adding
a new entity, follow the vertical slice:
migration → domain model → repository → service → handler → route → frontend
api module → feature page.
**Account balances are derived, not stored** (migrations 0040 + 0041,
`accountBalanceExpr` in `account_repository.go`):
`opening_balance_cents + Σ(income) − Σ(expense) − Σ(transfers out incl. fee)
+ Σ(transfers in)`. Only the opening balance is editable — the bank-reported
number is set through `POST /accounts/{id}/reconcile`, which adjusts the opening
seed (the ledger's facts stay untouched). **Currency handling** (0041):
accounts are single-currency ISO-4217 rows; the reference rates come from the
public Frankfurter/ECB table with `open.er-api.com` filling the currencies the
ECB does not publish (COP, … — without the fill every peso amount silently
converted 1:1) and taking over the whole table when the ECB source is down
(cached 24h in the settings row `fx_rates`, served to the UI at
`GET /api/v1/fx/rates` and shown/prefilled in the UI; the cache carries an
`fxCacheVersion` marker — bump it when the fetcher's behavior changes, or
restarts keep serving a pre-change cached snapshot until the TTL expires).
Cross-currency conversions are **recorded once at save time and never
re-derived**: a cross-currency transfer stores the receiving leg
(`counter_amount_cents`/`counter_currency`, rate in `fx_rate`), its optional
`fee_cents` rides the row in the SOURCE account's currency (the sending side
loses amount + fee; the receiver gains only the converted amount), and an
expense/income row whose currency differs from its account (a bill paid by a
foreign-currency card) stores `account_amount_cents` — the converting balance
fold — instead of its raw amount. The user can override the reference rate on
both forms (`fx_rate` in the inputs — banks don't always follow the reference);
that override is stored per row and never re-applies globally. No rate known
(offline or an unlisted currency) degrades that one conversion to 1:1 with a
warning — never a failure. Migration 0041 intentionally does NOT backfill old
rows (re-deriving against today's rate would rewrite history; 0040's opening
balances already absorbed past effects). **The account register** (MoneyWiz
roadmap Phase 2): `GET /accounts/{id}/ledger?limit=&offset=` (handler caps
limit ≤ 200, default 50) returns
`{account, entries}` — the account with its derived balance plus the
transaction thread, newest first, each entry a transaction plus
`change_cents` (the row's own fold) and `running_balance_cents` (opening +
Σ over ALL rows to this one in `(date, id)` order, SQL window fold sharing
`ledgerRowChange` — the exact terms of `accountBalanceExpr`: foreign-currency
rows fold `COALESCE(account_amount_cents, amount_cents)`, transfers out
−(amount + fee), in + the recorded counter amount). A transfer belongs to
both accounts, like the activity filter. Invariant, repository-tested: the
last row of the FULL ledger equals the account's derived balance; windows are
fold-independent (the fold computes before LIMIT/OFFSET). View-only — no
writes touched. Frontend: AccountsPage rows link "Register" →
`/transactions?account={id}`; the transactions page pins the account (banner
name + balance, "show all activity" clears the param), reads the ledger
endpoint instead of the month list (all-time, page-50 "load older"), every
row shows the signed change as its value and "Balance {{balance}}" in the
subtitle, day totals are the Σ of changes (transfers count their
account-side effect here, unlike the neutral month view), and edits/deletes
re-render the register from page 0 (a nonce forces the refetch when the
offset was already 0). **The MoneyWiz account model** (roadmap Phase 4,
migration 0045) rests on semantics, not new money rules: the `credit`
account type was already valid end-to-end — spending a card makes the
derived balance negative (purchases are category expenses where they
happened) and a payment is a plain transfer that reduces the debt; transfers
never touch category spend, so payments are never budget-attributed.
`account_groups` + `accounts.group_id` are folder-style presentation
grouping with ZERO money semantics (flat, no nesting; membership lives on
the account row; a group is a UNIQUE name; delete ⇢ FK `ON DELETE SET NULL`
ungroups, accounts/transactions untouched) — service-validated
(`group_id` must exist), `GET|POST /api/v1/accounts/groups` +
`PUT|DELETE /api/v1/accounts/groups/{id}` registered BEFORE the `{id}`
wildcards; a new bag on a credit account is refused (`BagService.build` — a
bag partitions an account's own money, a card's balance is debt; existing
rows keep working). The **net worth split** is sign-based, not type-based:
`SummaryRepository.accountBalances` returns per-account rows of the same
`accountBalanceExpr` fold, `SummaryService.Glance` partition-converts them
into `assets_cents` (balances ≥ 0) and `liabilities_cents` (|negative|, a
positive magnitude) — invariant (unit-tested) `assets − liabilities ==
net_worth_cents` exactly, and the partition must precede currency grouping
or a +2000/−500 pair in one currency would cancel before the split sees it.
Frontend: AccountsPage renders group sections (name-sorted, ungrouped last,
empty folders hidden) with a groups management card, `group_id` in the
create/edit forms; the glance net-worth strip sections Assets/Liabilities
and the collapsed tile shows "incl. X in liabilities" when debt exists.
**Bags** (migration 0035) are **allocation envelopes — virtual partitions of one
account's balance**: the money never moves or is copied into the ledger; a bag's
balance is always derived per read as Σ `bag_allocations` − tagged spend.
Bags are plan-level rows, deliberately excluded from all aggregates (transaction
sums, dashboard totals); deleting a bag is a plain `CASCADE` delete that erases
its allocation ledger with it (an active-schedule delete guard arrives with the
unified scheduler, not before). Tagged spend is attributed with a `COALESCE`
per-line override (`bill_items.bag_id` → `bills.bag_id`); bill-linked expense
transactions stay out of the spend sums (`t.bill_id IS NULL` guard in
`TaggedSpend`) and carry the bill's bag only as a display-only mirror
(`bag_name` joined for the activity list). `TaggedSpend` folds the
migration-0041 conversion (`COALESCE(account_amount_cents, amount_cents)`)
exactly like `accountBalanceExpr` debits the account — a foreign-currency bill
drains the bag at the rate recorded on its expense transaction (one rounding
per bag × bill group, group currency = the paying account's currency), never
at today's reference snapshot; repository tests assert the drain == ledger
debit invariant. The lifecycle is
`open`/`closed`: a closed bag refuses allocations, rebalances and new spend
tags but keeps reading (reopen flips it back); **closing no longer demands a
zero balance** (decision 2026-10-28) — one balancing allocation zeroes the bag
at the close date (withdraw of a positive leftover → back to unbagged money,
fund of a negative deficit), note "Closed: <name>", left in the ledger as
ordinary history; the stamp `closed_at` is set on close and cleared on reopen.
Manual spend-tag tagging is still refused on closed bags. Allocations are signed
ledger rows with 4 kinds — `fund` (positive), `withdraw` (negative), `adjust`
(set-to-target: the service derives the signed delta from the live balance,
never a client-supplied delta), and `rebalance` allowed only through the
dedicated endpoint,
which posts two linked halves (`related_allocation_id` both ways, same account,
positive amount ≤ source balance) and refuses everything else. Targets are
optional and never enforced (only displayed + a year-close shortfall):
`GET /bags?year=YYYY` previews open bags' shortfalls against their targets as
of Dec 31 of that year, and the close-out is executed purely through the
regular rebalance/withdraw endpoints dated `YYYY-12-31` (posting into the
budgeted year shows the posted rows in a re-run preview — no bespoke state).
Names are unique among OPEN bags of one account. The API surface under
`/api/v1/bags` (literals `/year-close` and `/rebalance` before the `{id}`
wildcards): overview / CRUD / `PUT {id}/status` / allocations; a bag cannot be
re-pointed to another account. Expenses tag into a bag in three places — the
manual transaction form ("From bag", filtered to the chosen account's open
bags, refused on income/transfers), the bill review editor (a bill-level Bag
card next to Budget plus a per-line override next to the per-line Budget,
filtered to the chosen account's open bags; the backend refusal message names
the bag's home account), and `?bag_id=` on the activity list filter. The
backend validates cross-account bag tagging in `BagService`/`BillService`
(`checkBillBagAccount` on both confirm and update — the bill's expense account
must exist first, since a bag lives on one account). Frontend: `BagsPage`
(per-account sections with balance + unbagged/oversubscribed line,
create/edit/allocate dialogs, rebalance form, ledger list, year-close panel)
and the dashboard's `BagsBody` inside the tabbed `PlanningCard` (hidden when no
bags), both built
on the `.budget-card` budget styling; open-bag selects read
`bagsApi.overview()`. The unallocated remainder of an account is shown as
"Unbagged" and flags oversubscription (allocations > balance) inline.
**Budgets, Goals and Bags share one tabbed view** (`PlanningPage` at
`/planning`, sidebar/more item "Planning" + mobile bottom tab "Planning";
`/budgets` / `/goals` / `/bags` are `Navigate` redirects, tab chosen via
`?tab=`); each sub-page renders embedded (no `page` wrapper/title) inside the
tabs. On the dashboard the three cards collapsed into one `PlanningCard`
(tabbed; a section's body renders only with content — `BudgetsBody`,
`GoalsBody`, `BagsBody` — the card disappears when no layer qualifies, and the
first section with content wins the active tab). **Scheduled Actions**
(migration 0037, `scheduled_actions` + `scheduled_action_runs`) are the
unified scheduler for planned money movements — `ScheduledPage` is the fourth
`/planning` tab (`?tab=schedules`, label "Scheduled") and the dashboard has a
standalone "Coming up" card (`frontend ComingUpCard`: pending runs due ≤7
days plus overdue, one-click apply/dismiss, hidden when empty). Five kinds ×
three recurrences (`once`, `monthly`, `yearly` adds `month_of_year`); the
repeating day **derives from the start date** (2026-10-28 user decision,
replacing the old 1..28 day selector: the start date IS the pattern — it
repeats on that day-of-month, **clamped to the month's last day** when a
month is shorter, so day-31 plans land Feb 28 instead of skipping; the
client never sends `day_of_month`, an explicit one is refused — and the
derived day stores NULL when it exceeds 28, migration 0037's CHECK bound:
the stored field is a cache, `dueDatesRange` derives from the start date
when NULL). The **execution mode is the schedule's own `auto_apply` flag**
(migration 0046, 2026-10-28 user decision — no longer kind-inherent):
unchecked (every legacy row defaults here) = manual — the pending
occurrence stays the red alert (overdue or due ≤2 days) until one click
confirms, dismisses or skips it; checked = the movement executes itself on
each due date — the catch-up auto-applies `Kind.Virtual() || a.AutoApply`
in due order, dated AT the due date (a failed apply leaves the run pending
and logged). A nil `auto_apply` on PUT keeps the stored mode (the
carry_over pattern); the virtual bag kinds always run themselves
regardless of the flag (their checkbox doesn't even render) — except a
cross-account funding. **`bag_funding` gained an optional source
`account_id`** (2026-11-25): funding from the bag's own account (or none)
stays virtual/system-applied (a bag allocation row only, no stored balance);
a source that DIFFERS from the bag's account moves the money in first with a
real internal transfer, written atomically with the fund allocation
(`BagService.FundFrom` → `BagStore.CreateFunding`, one SQL transaction so a
retry never doubles the money), same-currency only (a cross-currency funding
would need a recorded conversion the allocation cannot carry). That
cross-account funding is a real balance movement, so `effectiveVirtual` (the
helper behind the catch-up's auto-apply, the early-apply refusal and the
register's "runs itself" marker) treats it like `account_transfer`: it
follows the schedule's `auto_apply` flag — manual by default, the checkbox
renders — instead of auto-applying unconditionally. The payables rows carry
`auto_apply` accordingly. A scheduled expense carries
the manual form's optional **"From bag" tag** (payload `bag_id`:
expense-only, the account's own open bag — each applied occurrence drains
that reserve like any tagged spend)
(`POST /runs/{run_id}/apply|dismiss|skip`; apply writes via `TransactionService`
— transfers get `CounterAccountID` — or pure status change for purchases;
**early payment** — MoneyWiz rule, the due date is a deadline not a gate:
`ApplyRun` accepts a future-due confirm-first run and `executeRun` dates the
movement at `min(due, today)`, so money that left now is never written dated
ahead while the run keeps its plan due date; virtual kinds refuse early
apply — they auto-apply exactly on their due date, and transactions stay
not-future-dated). Runs **materialize lazily** on reads
(`ScheduledActionService.EnsureUpcoming`, wired into `SummaryService.RangeSummary`
and the schedule endpoints; no cron): due dates in a 31-day-lookback /
2-month-ahead window, `UNIQUE(action_id, due_date)` idempotency, auto-applied
in due order — a virtual run refused (closed bag) or a real movement's failure
leaves the run pending with a logged warning, so the reminder nags instead of
silently losing the occurrence. Edits affect future occurrences only: pending
runs are deleted and regenerated (the UNIQUE index keeps applied /
dismissed / skipped rows from being re-created); `DELETE` is unconditional
(user decision 2026-10-28 — a deleted schedule keeps no history: run rows
cascade, the movements already written stay as ordinary transactions, and
`POST {id}/archive` remains the soft alternative that keeps the plan's
history viewable — archived schedules' runs are hidden from every list
read via the `a.archived = 0` join filter). `BagService.Delete` refuses while a
non-archived virtual-kind schedule targets the bag
(`ActiveActionsTargetingBag`). The service takes `today` from the handler
(server-clock, like `Glance`) and tests live in
`internal/service/scheduled_action_service_test.go`. The **occurrences
register** (Phase 6, `scheduled_action_payables.go` — no migration) pages
ONE month at a time (final 2026-10-28 user decision, replacing the rolling
window): `GET /scheduled-actions/payables?month=YYYY-MM` (default the
server's current month) — occurrences derive from the same `dueDatesRange`
rules the materializer uses over that month, statuses merge from
materialized runs by (action_id, due_date) — pending=owed (badge shows the
due countdown), applied=paid, dismissed/skipped=neither totals column, no
run=projected (PayableProjected). **The viewed month materializes on
demand** (`widenWindow`, FORWARD side only — the backward side never
widens past the 31-day lookback so the lapse rule stays exact and old
unfollowed occurrences are never fabricated as history): navigating to any
future month creates its runs, so every pending row there is actionable.
Every active kind lists (`is_payable` marks the rows that fold totals —
income transactions and virtual bag movements ride their own rows but
enter neither column); a purchase lists even estimate-less (amount 0,
never summed) and prices in the base currency; tx/transfer amounts price
in the source account's currency (deleted account falls back to base);
virtual bag movements price in their bag's account currency. Totals are
per month AND currency, never cross-currency summed. The Schedules tab
renders this register (MoneyWiz-style card with prev/next month arrows —
the separate to-do feed AND the plans table were both collapsed into it,
the final 2026-10-28 user decision: ONE surface): per-row Apply/Dismiss/
Skip incl. **early payment** (confirm dialog names the record-at-today
case), row-level edit/archive/delete of the generating plan (the report
carries the plan fields; a created schedule flips the register to its
start month), the history collapsible lives at the card's bottom, and
auto-applies virtual kinds keep no Apply button. **Multi-user login**
(migration 0038, `users` + `sessions`) is a thin identity layer over the still
shared household dataset — one planner, not one per person. Boot seeds an
initial **admin** (`admin`/`admin`, `UserService.EnsureSeedAdmin` only on an
empty users table, hash computed at runtime, Warn log reminding to change the
password). Login is a **dropdown, not a username field** (`GET
/api/v1/auth/login-users`, pre-login-safe DTO without roles) + password →
`POST /api/v1/auth/login`; bcrypt hashes; DB-backed sessions hold a random
32-byte hex token served as HttpOnly `SameSite=Lax` cookie `hfp_session` —
unchecked "keep me logged in" is a browser-session cookie with a 12h server
TTL, checked is a 30d persistent cookie with a 30d session. `middleware.Auth`
guards every `/api` route (public allowlist: login-users, login, health;
non-API paths pass through), resolves the user per request (session lookup
JOINs users, so role/name changes take effect immediately) and clears an
expired cookie with a 401; the frontend's global 401 hook
(`onUnauthorized` in `api/client.ts`) flips `AuthContext` to logged-out and
`AppLayout` redirects to `/login`. `respondServiceError` maps
`ErrCredentials`/`ErrUnauthorized`→401, `ErrForbidden`→403. Own-account
endpoints under `/api/v1/me` (full name, password change — verify current +
min 4 chars + revokes every *other* session of that user, photo up to 10 MB
normalized by `imageproc` to a 256 px JPEG under `AVATARS_PATH`, replacing the
old file on disk). Admin-only `GET|POST /api/v1/users` (create family members
that appear in the login dropdown immediately), `PUT|DELETE /api/v1/users/{id}`
(edit username/full-name/admin flag, optional password reset that revokes all
of that user's sessions, delete with guards: no self-deletion, no removing the
last administrator), and `GET /api/v1/users/{id}/photo` (serves any avatar to
any logged-in user); `requireAdmin` → 403. There is no per-user data
isolation — every account, bill, budget is visible to everyone (the roadmap's
"personal vs shared ownership" question: accounts may one day be owned by a
member or shared by the household). `/riverui` carries its own session guard
at its mount points (`middleware.RequireSession`: unauthenticated browsers
redirect to `/login`, non-browser requests get a 401) — it can retry and
cancel jobs, so it stays behind the household login. Deliberately still
open: the seeded `admin`/`admin` is never force-refreshed at first login and
there is no CSRF token (SameSite=Lax + no cross-origin credentials is the
whole defense — accepted for the private-LAN posture).