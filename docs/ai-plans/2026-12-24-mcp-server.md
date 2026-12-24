# Implementation plan — MCP server in the BatchVault backend

**Revision 4 · In progress · Stages 1, 2 and 3 approved 2026-12-24**

## Goal, scope and acceptance

The owner can ask an AI assistant to add a client, create an order and change an order status. The assistant works through an MCP endpoint built into the Go backend and connected via the personal MCP Gateway.

**In scope: 7 tools**

| Tool | Kind | Behavior |
|---|---|---|
| `find_clients` | read | Search by name, phone, Telegram or Instagram. Returns ID and contact handles, not the address |
| `find_products` | read | Search by name. Returns ID, name, package, price, workspace currency and whether the cost is complete |
| `list_orders` | read | Filter by status, client and date; newest first; 20 by default, 100 at most |
| `get_order` | read | One order with lines, total and client name |
| `create_client` | write | Name and surname required; contacts, address and source optional |
| `create_order` | write | Client ID, lines, optional date and comment. Status is always `new` |
| `update_order_status` | write | `new`, `in_progress`, `ready`, `finished`, `canceled`. Returns previous and new status |

The four read tools are the minimum needed to turn names into IDs and to check the result.

**Out of scope:** deleting anything, editing order lines or clients, custom flavors in sets (the default composition is used), recipes, cooking, stock, prices, profit, OAuth, access for other users, UI for tokens.

**Acceptance**

1. An order created through MCP is stored identically to the same order created through `POST /api/orders`, including cost snapshot and push notification.
2. Repeating a create call with the same `request_id` returns the first result and creates nothing.
3. A status change through MCP has the same stock effects as `PUT /api/orders/:id/status`.
4. A missing or wrong token gets 401. Data from another workspace is never returned or changed.
5. Without MCP configuration the backend behaves exactly as today.

## Current and desired behavior

- Baseline: `origin/main` at `f4c51e9`. The current checkout (`codex/cooking-yield-73`, `17cf803`) has the same tracked content. `go test ./...` passes on it.
- Order creation lives in `addCostedOrder` (`controllers/orders_costing.go`), status changes in `UpdateOrderStatus` (`controllers/orders.go`), client creation in `AddClient` (`controllers/clients.go`). All three mix HTTP handling with business logic, so MCP cannot call them directly.
- API access uses a 24-hour JWT, which does not suit a permanently connected MCP client.
- The archived `jerky-vault-mcp` targets SDK 0.4 over stdio and predates workspaces and costing. It is not reused.

```mermaid
flowchart LR
  A[AI assistant] --> G[MCP Gateway]
  G -->|Bearer token, internal network| M["/mcp on port 8081"]
  M --> O[Shared order and client operations]
  R["/api on port 8080"] --> O
  O --> DB[(PostgreSQL)]
```

## Assumptions and decisions

| Decision | Choice | Reason |
|---|---|---|
| Transport | Streamable HTTP, stateless, JSON responses | No sessions to lose on restart |
| SDK | Official `modelcontextprotocol/go-sdk` v1.9.1 | Same version as `mcp-gateway`; requires Go 1.25, which the Dockerfile already has |
| Port | Separate listener, 8081 | The public API router targets the API; MCP stays internal unless someone routes to it |
| Token | One static token; only its SHA-256 hash is in the environment | Single user, no new UI or table. Revoked by changing the variable and restarting |
| Identity | Fixed user and workspace IDs in the environment | A tool call cannot select another workspace |
| Price | Catalog price unless the caller passes one | The result echoes prices and total so the assistant can report them |
| Duplicate clients | Same name and surname, or same phone/Telegram/Instagram, returns candidates instead of creating | Override with `allow_duplicate: true` |

A password change does not revoke the MCP token. The token is revoked separately.

**To check before deployment, not blocking the code:** the live compose file, network names and Traefik rules for `/root/jerkyvault` on the current VPS, and whether the Gateway reaches the backend by internal name.

## Files, contracts and impact

| File | Change |
|---|---|
| `controllers/orders_costing.go`, `orders.go`, `clients.go` | Extract `CreateOrder`, `ChangeOrderStatus`, `CreateClient` taking an actor (user, workspace, role). HTTP handlers become thin wrappers with unchanged responses |
| `internal/mcpserver/` (new) | Config, token check, tool definitions, compact result types, error mapping |
| `models/mcp_request.go` (new) | Idempotency record: workspace, tool, `request_id` (unique together), payload hash, result ID |
| `database/database.go` | Add the new table to auto-migration |
| `main.go` | Start the MCP listener only when configured |
| `go.mod`, `go.sum`, `Dockerfile` | SDK dependency; `EXPOSE 8081` |
| `README.md`, `CLAUDE.md`, `AGENTS.md` | Setup, tools and token rotation |

**Environment (new, optional):** `MCP_TOKEN_SHA256`, `MCP_USER_ID`, `MCP_WORKSPACE_ID`, `MCP_LISTEN_ADDR` (default `:8081`). None set: MCP is off. Partly set or invalid: startup fails with a clear message.

**Contracts**

- Every request compares the token hash in constant time, then rechecks workspace membership and role in the database.
- `request_id` is required for both create tools. It is saved in the same transaction as the created row. Same ID with different data returns a conflict.
- Status changes need no `request_id`: setting the current status again is already a no-op.
- Known business errors (incomplete product cost, unknown client, stock conflict) reach the assistant as readable tool errors. Internal errors are logged and returned as a generic message.
- Logs contain tool name, duration and outcome, never arguments, contacts or the token.
- Read tools carry `readOnlyHint`. `update_order_status` carries `destructiveHint`, because `finished` and `canceled` affect reserved stock.
- The listener has its own limit of 60 requests per minute, a request body limit and timeouts.

**Database impact:** one additive table. REST contracts, web and iOS clients are not affected.

## Execution and model allocation

Work happens on a new branch `claude/mcp-server` in a separate worktree from `origin/main`, leaving the current checkout and its untracked plans alone.

| Step | Executor | Depends on | Acceptance |
|---|---|---|---|
| 1. Extract shared operations, no behavior change | Lead, inline: touches transactions and stock logic | — | Existing tests pass without edits |
| 2. Idempotency model and transaction hook | Lead, inline: small and coupled to step 1 | 1 | Repeat and conflict tests pass |
| 3. MCP package, tools, auth, wiring, tests, docs | Sonnet subagent: bounded once the contracts above are fixed. Owns `internal/mcpserver/`, `main.go`, `go.mod`, docs; must not edit `controllers/` | 1, 2 | All checks below |
| 4. Review of the real diff | Separate Opus reviewer: auth, workspace isolation, idempotency | 3 | Findings fixed or answered |

## Verification and manual QA

All planned, none run yet, except the baseline test run above.

| Requirement | Check |
|---|---|
| REST unchanged | Existing suite, `go vet ./...` |
| Same result via MCP and REST | Create the same order both ways, compare stored rows and events |
| Idempotency | Repeat, repeat with different data, concurrent repeat on PostgreSQL |
| Isolation | IDs from a second workspace are rejected by every tool |
| Auth | No token, wrong token, viewer role, removed membership |
| Status | All five values, invalid value, order with reserved stock |
| Configuration | Off by default, partial configuration fails |
| Real protocol | SDK client over HTTP: list tools, find client, create order, change status |

PostgreSQL checks use a disposable local container, never production.

## Risks and recovery

- **The assistant picks the wrong client or product.** Search returns distinguishing details, create results echo names, prices and total. A wrong order can be canceled through MCP.
- **Refactoring breaks order creation.** Step 1 is a separate commit verified by the untouched existing tests.
- **Token leak.** Exposure is limited to the 7 tools in one workspace and an internal port. Rotate the variable and restart.
- **Rollback.** Remove the `MCP_*` variables to switch it off, or deploy the previous image. The extra table can stay.

## Stage 2 (amendment, revision 2)

Delivered as a separate PR on top of stage 1. It moves these items out of the stage 1 exclusions:

1. **Edit an order:** quantity, price, date, comment, adding and removing lines. Uses the same rules as `PUT /api/orders/:id`, including the check that the order has not changed since it was read.
2. **What to cook:** a read-only summary of open orders, available stock, shortages and the purchase list, taken from existing backend calculations. Nothing is reserved or saved.
3. **Edit a client and see their order history**, so a previous order can be repeated through `create_order`.

| Tool | Kind | Contract |
|---|---|---|
| `get_client` | read | Client with contacts, address and source, the number of all orders, and the latest orders with lines (5 by default, 20 at most) |
| `update_client` | write | Changes only the given fields. An empty string clears an optional field; name and surname cannot be empty |
| `update_order` | write | Changes the date, comment and lines; everything not mentioned stays. Lines are addressed by `line_id`. `expected_updated_at` from `get_order` is required, and a stale value returns `order_changed` |
| `plan_cooking` | read | New and in-progress orders (at most 100, oldest first) or the given ones, which may be ready. Returns needed and remaining finished weight per flavor, free stock counted, base ingredients to buy, active cooking runs and orders that cannot be planned |

- `get_order` and `create_order` also return `updated_at`, `line_id` and `customized`.
- `update_order` needs no `request_id`: repeating it fails on `expected_updated_at`, so a product is never added twice.
- `plan_cooking` takes ready packages first, then loose product. It needs `COOKING_ENABLED=true`, otherwise it returns `cooking_disabled`.
- Limits: the purchase list has base ingredients only, and raw ingredients already at home are unknown. Custom flavors cannot be chosen through MCP.

## Stage 3 (amendment, revision 4): personal tokens

Requested by the user on 2026-12-24, who then clarified that the service is multi-tenant: every user has their own tokens, and a token reaches only its owner's data. Replaces the token, user and workspace variables, which have never been deployed.

- **Storage:** `mcp_tokens` with user, workspace, name, SHA-256 hash, creation, expiry and last use times. Revoking deletes the row. The value is shown once.
- **API:** `GET`, `POST` and `DELETE /api/profile/mcp-tokens`, limited to the caller's own tokens. The workspace must be one the caller belongs to. At most 10 tokens per user, lifetime up to 366 days or unlimited.
- **MCP:** user, workspace and current role come from the token and the database on every request. The rate limit and `request_id` are per user.
- **Configuration:** `MCP_ENABLED=true`, plus the optional listen address.
- **Web:** a section in the profile page, hidden when the server does not offer MCP.
- **Logs:** GORM no longer prints query values, which could contain client contacts.
- **Exposure:** the listener stays internal. Before publishing it, a proxy must add TLS and a per-address limit for requests without a valid token.

## Approval and execution record

- Approved by the user on 2026-12-24: revision 1, steps 1-4, commits on `claude/mcp-server`, push and a draft PR.
- Added by the user on 2026-12-24: stage 2, items 1-3.
- Stage 3 was approved by the user on 2026-12-24 with the log fix, then widened by the user from one person to all users.
- Steps 1 and 2 were committed together: both rewrite the same functions.

**Stage 1 results (2026-12-24)**

- Steps 1-2 by the lead, step 3 by a Sonnet subagent, step 4 by a separate Opus reviewer.
- Run and passed: `go vet`, the full test suite with PostgreSQL 18, race tests for the MCP package and the shared operations, Docker image build (before the review fixes), and an end-to-end run of the real binary on an empty PostgreSQL database.
- The review found no critical defects. Fixed: JSON-RPC batches bypassing the rate limit, a 500 instead of 404 for a negative order ID in REST, unbounded prices, concurrent duplicate clients, unclear replay of a deleted result, empty names of archived products.
- Additions to the plan: `has_more` in searches, a price and quantity ceiling in MCP, requests with an `Origin` header are refused.
- Not run: connection through the MCP Gateway, anything on the server.
- Known limitation, not introduced here and fixed in stage 3: GORM's default logger can print client contacts in slow or failed queries.

**Stage 2 results (2026-12-24)**

- Implemented by the lead. The contracts above were written down together with the code, not before it.
- Run and passed: `go vet`, the full test suite with PostgreSQL 18, race tests for the MCP package.
- Reviewed by a separate Opus agent. REST updates, workspace isolation and the viewer role were found sound. Fixed: one order with an outdated custom configuration made the whole `plan_cooking` call fail; replacing a line with the same product in one `update_order` call reused the old line or was refused; stock beyond 100 lots was left out without a warning. Tests were added for the gaps the review named.
- Not run: Docker image build for this stage, connection through the MCP Gateway, anything on the server.

**Stage 3 results (2026-12-24)**

- Run and passed: `go vet`, the full test suite with PostgreSQL 18, race tests for the MCP package, and an end-to-end run of the real binary with two registered users: each token saw only its own workspace, revoking worked at once, and no token or contact appeared in the log.
- Reviewed by a separate Opus agent: no access across tenants was found. Fixed: `request_id` shared between users of one workspace, query values still logged by `Scan`, the token limit under parallel requests, a rate limit that a new token reset, the name of a left workspace shown in the list, unclear errors for bad input, and the web section vanishing when the list fails to load. Tests now cover stock isolation.
- Left as is: a token works again if a removed member is added back. Membership cannot be managed through the API yet.
- The Docker image builds.
- Not run: connection through the MCP Gateway, anything on the server.

Needs separate approval: merge (publishes a new production image), publishing `/mcp` to the internet, VPS configuration, deployment, adding the server to the MCP Gateway.
