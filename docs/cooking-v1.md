# Cooking v1 and finished stock

Cooking v1 follows orders → approximate finished demand → actual prepared main ingredient
by flavor → scaled marinades → usable output → one or more packing operations.
It is separate from legacy cooking sessions and ingredient inventory. A run can
include orders, make-ahead grams, or both. No purchase quantity, waste ledger, or
immediate packing is mandatory. Usable output is measured after nonconforming
pieces are excluded. Historical order costs and manual costing remain unchanged.

## Capability and rollout

`COOKING_ENABLED` defaults to false. When true, workspace responses advertise
`capabilities.cooking_v1: true` (the capabilities value is an object). New run
creation, plan previews, standalone preparation calculation, and initial/return
stock entry require the flag. Existing run lifecycle, stock reconciliation,
operation receipts and order stock hooks remain available when disabled.
Viewers may read and preview, but cannot write cooking data or change tracked
orders through either legacy order update endpoint or deletion.

Deploy the additive backend schema before enabling clients. Enable the flag only
after separate deployment approval and an isolated acceptance run. This change
contains no deployment or production data migration execution.

## Contract

All endpoints are under `/api`, JWT-authenticated and scoped by workspace
middleware (`X-Workspace-ID`, with the existing personal-workspace default).
Quantities in the new contract are decimal **strings**, precision at most 0.001;
pack counts are whole numbers. The existing order/package APIs retain their
formats. Dates accept `YYYY-MM-DD` or RFC3339; responses use RFC3339.

| Method | Path | Purpose |
| --- | --- | --- |
| POST | `/cooking/plan-preview` | Read-only demand, main-ingredient weight guidance, stock and active-run warning |
| POST | `/cooking-runs` | Create a plan and reserve explicitly selected stock |
| GET | `/cooking-runs?cursor=…` | Up to 50 newest runs; string `next_cursor` or null |
| GET | `/cooking-runs/:id` | Frozen plan, preparation, output, history, current lots/version |
| PUT | `/cooking-runs/:id/plan` | Explicit replan before cooked output, clearing preparation |
| POST | `/cooking/preparation-preview` | Actual main ingredient and scaled ingredients, without persistence |
| PUT | `/cooking-runs/:id/preparation` | Save main ingredient allocation and recipe snapshots |
| POST | `/cooking-runs/:id/packing-preview` | Read-only packing consumption and shortages |
| POST | `/cooking-runs/:id/results` | Usable output, optionally with atomic first packing |
| POST | `/cooking-runs/:id/packings` | Subsequent partial packing |
| POST | `/cooking-runs/:id/archive` | Archive and release source holds; preserve order reservations and history |
| GET | `/cooking-stock` | Lot balances, reservations, available amounts and last 200 events |
| POST | `/cooking-stock/adjustments` | Initial stock, returns, waste, signed correction |
| GET | `/cooking/operations/:operation_id` | Recover a committed result after an unknown outcome |

The source plan input contains `order_ids`, `extras` (`recipe_id`, `finished_g`),
optional explicit base-row selections, selected stock lots and quantities, and
acknowledged active-run IDs. Replan previews also include `run_id` so the run's
own held stock is available without hiding already consumed coverage. Create
rejects `run_id`. Create/replan bodies are flat: plan fields plus `title`, `date`,
`source_signature`, `stock_version`, `operation_id` (and `version` for replan).

The preview includes `stock_options` for matching orders and loose flavors.
Join each `lot_id` to `stock.lots` for the unit and name. `max_quantity` is
the absolute selectable amount with all other choices fixed, including the
run's own remaining holds. It is a decimal string. A zero ceiling may carry
`incompatible_composition` or `no_remaining_demand`. Unavailable lots can be
absent. Retain a way to remove invalid choices even when preview fails.
Older servers omit the field. An empty array means no available options.

Submit positive `stock_uses` entries with `lot_id` and decimal-string `quantity`.
Count whole packs first against the same ordered product. Exact grams grouped
by recipe must match the saved lot. A price edit increments the catalog version
but leaves an otherwise matching pack eligible after refresh. Recipe IDs do
not identify historical ingredient formulations. Loose grams reduce remaining
flavor demand. A preview never reserves stock. Save using the fresh signature
and versions. Refresh and confirm again after a conflict.

Choose orders explicitly across dates. The server groups finished demand by recipe
and keeps order lines and package counts separate. A preview failure retains
the first HTTP error and may include an `issues` array. Each entry has
`code`, `message`, `field`, `action` and the relevant identifiers
(`order_id`, `order_item_id`, `product_id`, `package_id` or `recipe_id`).
Recovery actions include `review_order`, `edit_product`, `edit_package`,
`edit_recipe` and `select_base`. Unavailable orders return 404 without catalog data.

Preview success may contain `plan.issues`. A flavor with no mass base returns
`base_missing` and needs a recipe edit. One candidate is automatic. For multiple
candidates, resolve `base_selection_required` with a map such as
`"base_selections": {"17": 42}`, where 17 identifies the recipe and 42 identifies
its recipe ingredient row. Preview again before saving. Missing yield
(`planned_yield_missing`) allows a draft without a suggested weight.

Echo the opaque preview signature only for the quoted workspace, run, sources,
lot selections and net demand. Preparation uses the persisted run signature.
After a conflict, refresh, compare and ask for confirmation before resubmitting.
Use the operation receipt to resolve a lost response. Replan accepts a calendar
date (`YYYY-MM-DD`) or RFC3339 timestamp and preserves the date when omitted
or empty.

A read run exposes `plan_input` preserving make-ahead extras and projecting only
**remaining held** quantities from its original selected source lots. Consumed
and released selections cannot become fresh reservations when replanning.
Clients must preview again and explicitly confirm replan. Replanning after usable
output is rejected. Catalog changes do not rewrite cooked specifications.

Preparation requires every planned flavor exactly once, including explicit zero
for unused flavors. The selected base must be a recipe ingredient of type `base`
with a mass unit; ambiguous bases require a choice. This can be any mass-based
main ingredient, selected by recipe role rather than name or food category.
Existing `*_meat_g` JSON field names represent this main ingredient weight in
grams and remain unchanged for client compatibility. `prepared_meat_g` need not
all be allocated. Per-flavor `ingredients` contains marinade ingredients; combined
`ingredients_total` includes the actual main ingredient normalized to grams. Grams and
milliliters are never added together or converted without a density.

The actual result uses `actual_usable_g` entries, one per flavor, including zero.
Packing uses product IDs from the frozen plan and explicit source lots where
needed. Ordinary packs consume their recipe grams; assortment packs consume the
frozen component grams. Missing quantities or negative balances fail atomically.
Initial/return adjustments create a new lot using exactly one recipe ID (grams)
or product ID (whole packs). Waste subtracts a positive magnitude from a lot.
Correction applies a **signed delta**, not a replacement balance. Reason is
required. Reserved quantities cannot be removed by correction or waste.

## Persistence and concurrency

Seven additive tables store runs, flavor snapshots, linked order items,
workspace stock version, lots, allocations and operation events. There is no
legacy backfill and no reinterpretation of historical costs. Database constraints
prevent negative quantities or reservations beyond lot quantity.

Inventory mutation first locks the workspace state row, then run/order/source
rows as needed. Catalog snapshots lock packages, products and recipe parents;
recipe ingredient writers use the same parent lock. Inventory writes use READ
COMMITTED. Legacy full order edits retain REPEATABLE READ for a consistent cost
graph, plus the workspace lock and bounded retries for PostgreSQL serialization
or deadlock errors. Tracked viewer authorization runs inside this transaction.

Every physical mutation has a stable UUID `operation_id`. The event receipt,
quantity changes, snapshots and stock-version increment commit atomically.
Replay with the same operation and payload returns the stored result before
checking stale versions. Reusing an ID with another payload/path is a conflict.
A missing operation receipt is HTTP404; a committed lookup returns
`{ "status": "committed", "result": … }`. Clients persist the exact body and
scope it by server, account and workspace; context switches cannot replay it
elsewhere. After receipt recovery, clients refetch current state.

Held package allocations are tied to order item and product. Finishing an order
consumes held packages once; repeated finish calls or reopening do not restock
previously issued packages. Cancel/delete/item removal releases remaining holds.
Changing the product on a reused item ID does not inherit another product's
consumed coverage. Returns require an explicit stock event. Legacy untracked
orders retain their existing stock-free behavior. Cooking writes emit no push;
legacy order notifications occur only after a committed transition.

## Verification and rollback

Pure tests cover exact recipe scaling, unit aggregation, yield guidance and
assortment consumption. Store tests exercise real PostgreSQL when
`COSTING_TEST_DATABASE_URL` names a disposable localhost database named
`costing_test`; otherwise nonconcurrent tests use isolated SQLite. Tests create
and drop unique schemas. Controller tests exercise mutation replay, both order
completion routes, workspace isolation, viewer restrictions and feature rollback.

Run affected suites with `go test ./services ./controllers ./database`. The
PostgreSQL suite additionally checks concurrent packing and a catalog commit
between order reads. Web/mobile clients have separate transport and UI checks.

To stop new work, disable `COOKING_ENABLED` while keeping this backend version's
ledger and order hooks. Hide new-entry UI through capability refresh. Preserve
all ledger tables and receipts; do not drop tables or revert to an older backend
that ignores outstanding holds/issued quantities. Correct stock through explicit
reasoned adjustments. Deployment and destructive schema rollback require
separate review and approval.

## Physical packaging history

Sale units and pouches are separate quantities. The stock calculation continues
to consume the frozen product composition once per sale unit. A kilogram sold
as one product and split into five large pouches consumes 1 kg and creates one
stock unit. With a whole bag price of 12 RSD it records 60 RSD in packaging.
Selecting already packaged stock in planning creates no new usage record.

The additive migration creates packaging materials, defaults and usage records.
Material cost is per whole bag in the workspace currency, with up to four
decimal places. A half piece contributes 0.5 bag equivalents. Filled and spoiled
pieces both consume material. The system tracks material consumed, not how many
bags were opened or how many offcuts remain. A blank cost is unknown. A zero
cost is valid. Switching currency suppresses old prices until they are updated.

The server calculates exact row costs and rounds the operation total once.
An operation spanning several products stores the rounded amount on one
usage record. Run history adds saved totals separately for each currency.
Material names, prices, counts and piece sizes are immutable snapshots.
A missing price or an unrecorded product marks the session incomplete.
Legacy packings remain unrecorded. A result without packing has no session.

The workspace stock lock serializes material and packing writes. An initial
packing uses the outer results operation ID. Failed writes roll back the
output, reservations and usage together. Recovery reuses the original body
and operation ID. See the [HTTP contract](../API_DOCUMENTATION.md#actual-packaging-use).
Packaging records never modify order snapshots, package estimates, sales
prices or dashboard profit. Preserve all three tables during rollback.

## Production cost and profit

Enable both `PRODUCTION_PROFIT_ENABLED=true` and `COOKING_ENABLED=true` to
advertise `production_profit_v1`. The production profit flag defaults off.
The additive cooking migration installs workspace cost settings and a
versioned cost ledger. Existing stock and historical order estimates stay
unchanged. Disable the profit flag to hide cost entry and reports. Keep
the ledger, cooking stock hooks and the new backend installed to preserve
outstanding debits and replay receipts.

A saved quote freezes input rates, prices and overrides. Preparation can
store an informational review. Output and packing each require their own
current quote when a cost input is supplied. The server records the unit
cost of usable food by flavour, keyed by the stock lot. An output with zero
usable grams records a loss. During packing, each source lot supplies a
proportional share of its flavour to every participating product. The
packaged origin retains source lot IDs, grams, monetary shares and the
operation ID. Filled and spoiled materials and packing time are charged
once. Reusing sealed units never creates new packaging expenses.

The stock transaction writes one issue debit per consumed allocation.
Ready orders remain previews. Reopening excludes the sale from totals and
does not restore stock. Re-finishing reuses the same debit. An unmatched
issue is flagged for review. Positive corrections of unknown provenance
make the remaining lot incomplete. Losses outside orders stay separate.
All monetary allocations use rational arithmetic and currency minor units.
Largest remainders are reconciled across components, products and remaining
inventory. No currency conversion or automatic history reconstruction occurs.

The original dashboard and saved order estimates remain independent.
The new report includes production and packing only. It does not infer
payments, taxes, rent, delivery costs or business-wide net income.

## Variant packing and shopping (3.5)

Order configuration snapshots and stock variant columns are additive.
A physical variant key covers catalogue product, package and the canonical
multiset of recipe, grams and portion count. Names, prices and notes have
no effect. Compact numeric handles are checked for collisions within a plan.
Full keys are compared for sealed stock. Standard stock with unknown splits
cannot satisfy configured lines. Saved order IDs determine coverage.
One unambiguous material default can be scaled to the requested portions.
For mixed defaults, review material rows or explicitly leave usage unknown.
A recorded split must match the configured number of filled pieces.

The shopping list converts each selected base to grams and applies yield
to uncovered demand before summing by ingredient. Rounding follows grouping.
Missing yield or base selection stays visible in recipe issues.
Preserve all order, lot and cost records on rollback. Keep a variant-aware
reader and suspend configured writes until all participants can use 3.5.

## Resuming on another phone

With COOKING_ENABLED=true, set COOKING_PROGRESS_ENABLED=false to suspend new
starts without stranding ongoing work. The migration adds one journal per
workspace and run plus durable operation receipts. Existing preparations
remain manual until explicitly tracked. Changing a journal takes the workspace
lock but leaves run and stock versions, orders, expenses and packaging alone.

An overdue load still occupies its dryer. Multiple loads on the same dryer
must not overlap across active runs. Finish each load and account for all
prepared grams before submitting results. Confirm packed quantities against
available output. Only the results transaction posts initial stock and costs.
Release tracking before a manual replacement, replan or archive. Release ends
tracking permanently for that run and preserves its history.

A clean installation recovers the last acknowledged snapshot after login to
the same server and workspace. Unsent edits and local conflict backups require
the original installation. Keep it until pending writes are acknowledged.
