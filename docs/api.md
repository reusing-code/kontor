# REST API reference

Paths in the tables are relative to `/api/v1`. The `/auth/*` routes and the bank consent callback are public. For other routes, send `Authorization: Bearer <token>` with a login JWT or a [personal access token](mcp.md#token-scopes). A personal token permits only the reads and writes listed for its scopes; other operations require a login JWT. Using a token outside its scopes returns `403` (`insufficient_scope`).

Routes of modules a user has disabled return `403` with code `module_disabled`; the data stays in the database and everything returns when the module is re-enabled.

Contracts, purchases, vehicles, vehicle costs and their categories are validated the same way on every path (REST, MCP drafts, accepting drafts, the per-row checks of the item imports): names are trimmed and required, dates are `YYYY-MM-DD`, amounts, mileages and months must not be negative (months at most 1200), and text is capped at 200 characters (URLs 2048, comments 10000). A violation is a `400` naming the field. Importing an export file does not apply these rules.

The server also exposes `/healthz` (liveness), `/readyz` (readiness) and `/metrics` (Prometheus) at the root. Agent clients use the separate [MCP endpoint](mcp.md).

## Paging

Lists marked *paged* take `limit` (default 100, at most 500; a larger value is reduced to 500) and `offset` (default 0) and answer `{items, offset, total}`: `offset` is where the page starts (at most `total`; an offset past the end gives an empty page) and `total` counts the items on all pages. `limit=all` returns the whole list and ignores `offset`. A `limit` of 0, a negative or a non-numeric value is a 400.

## Authentication and tokens

| Method | Path | Description |
|--------|------|-------------|
| POST | `/auth/register` | Register user (403 `registration_closed` while registration is closed, see `REGISTRATION_ENABLED`) |
| POST | `/auth/login` | Login (returns JWT) |
| GET | `/auth/config` | Public: `{registrationOpen}` for the login page |
| GET/POST | `/tokens` | List / create personal access tokens (JWT only; the raw token is returned once) |
| DELETE | `/tokens/{id}` | Revoke a personal access token (JWT only) |

## Settings, modules and data portability

| Method | Path | Description |
|--------|------|-------------|
| GET | `/export` | Download all user data (v2 envelope) |
| GET | `/modules/{module}/export` | Download a single module's data |
| POST | `/import` | Import an export into empty, enabled modules; returns `{restored, warnings}` (see [importing an export](#importing-an-export)) |
| POST | `/modules/{module}/import` | Import a single module's section |
| DELETE | `/modules/{module}/data` | Delete everything in a module, enabled or not, and create its default categories again (JWT only). `409` with `code` `bank_connected` (disconnect the banks first) or `data_run_active` (an import or deletion is running) |
| GET | `/modules` | List modules and their enabled state |
| GET | `/capabilities` | Server-wide feature flags (`{"llm": bool, "llmVision": bool, "bankImport": bool}`) |
| GET/PUT | `/settings` | Settings incl. enabled modules |
| PUT | `/settings/password` | Change password (8 characters to 72 bytes); ends every login session and returns `{token}` for the current one |
| PUT | `/settings/email` | Change the email address (`{currentPassword, newEmail}`); returns the user, sessions stay valid. 400 for an invalid address or a wrong current password, 409 when another account uses the address. Not reachable with a personal access token |

### Importing an export

The whole file is checked before anything is written. A file with a record Kontor cannot have exported is a `400` that names the type and ID of the first one, and nothing is stored: an ID that occurs twice, a cost entry of a vehicle that is not in the file, a cycle of ledger categories, two accounts with one IBAN, two imports of one file, an email account with invalid connection settings, or invalid settings.

References that lead nowhere but can be in an export are repaired, and `warnings` says how: missing categories and accounts are created under a "Restored …" name so their items stay reachable, a missing category or transfer partner of a transaction is cleared and the transaction needs review again, and paperless links of entities that are not in the file are skipped.

If storing the data fails, everything the import wrote is removed again, and what it replaced, such as the previous categories, comes back. The answer is then a `500` with `code` `import_failed`. In the rare case that this fails too, the `code` is `import_left_data`: empty the modules with `DELETE /modules/{module}/data` before the next try. An import runs on when the client disconnects; a second one started meanwhile is a `409` with `code` `data_run_active`.

## Contracts and purchases

| Method | Path | Description |
|--------|------|-------------|
| GET/POST | `/modules/{module}/categories` | List / create categories (module: `contracts` or `purchases`) |
| GET/PUT/DELETE | `/modules/{module}/categories/{id}` | Category CRUD (cascade deletes items) |
| GET/POST | `/categories/{id}/contracts` | List ([paged](#paging), by name) / create contracts in a category |
| GET | `/contracts` | List all contracts ([paged](#paging), by name) |
| GET/PUT/DELETE | `/contracts/{id}` | Contract CRUD |
| PUT | `/contracts/{id}/category` | Move to another category (`{categoryId}`); returns the contract with a new `updatedAt` and its links, documents and source email unchanged. 404 for an unknown contract, 400 for an unknown category or one of the purchases module; the current category is a no-op that changes nothing |
| GET | `/contracts/upcoming-renewals` | Renewals by date (`cancellationDate` of a contract is the last day on which notice can still arrive) |
| POST | `/contracts/import` | Batch JSON import (see [item imports](#item-imports), format in `contract-import-spec.txt`) |
| GET/POST | `/categories/{id}/purchases` | List ([paged](#paging), newest purchase date first) / create purchases in a category |
| GET | `/purchases` | List all purchases ([paged](#paging), newest purchase date first, undated ones last) |
| GET/PUT/DELETE | `/purchases/{id}` | Purchase CRUD |
| PUT | `/purchases/{id}/category` | Move to another category, like the contract move |
| POST | `/purchases/import` | Batch JSON import (see [item imports](#item-imports), format in `purchase-import-spec.txt`) |
| GET | `/purchases/summary` | Purchase spending stats |
| GET | `/contracts/summary` | Contract dashboard stats |

## Vehicles and costs

| Method | Path | Description |
|--------|------|-------------|
| GET/POST | `/vehicles` | List / create vehicles |
| GET/PUT/DELETE | `/vehicles/{id}` | Vehicle CRUD |
| GET | `/vehicles/{id}/summary` | Vehicle cost summary + projection |
| GET/POST | `/vehicles/{id}/costs` | List ([paged](#paging), newest date first) / create cost entries |
| POST | `/vehicles/{id}/costs/import` | Batch JSON import of cost entries into the vehicle (see [item imports](#item-imports), format in `cost-import-spec.txt`); 404 for an unknown vehicle |
| GET | `/costs` | Cost entries of all vehicles as a plain array (not paged), newest date first (ties by ID); `[]` when there are none |
| GET/PUT/DELETE | `/costs/{id}` | Cost entry CRUD |

### Item imports

The contract, purchase and cost imports take a `multipart/form-data` request with a `file` field holding a JSON array, at most 10 MiB for the whole request (413 `body_too_large` above). A broken form, a missing `file` or invalid JSON is a 400. Each row is validated like the create endpoint and created on its own (the import is not atomic); the answer is `{created, errors: [{row, error}]}` with 1-based row numbers. Contract and purchase rows name their `category`: it is matched case-insensitively by name, by the suffix of a predefined category's name key (`insurance`, `pcHardware`) and by known translations (`Versicherung`), and a missing one is created once per import. Cost rows have no vehicle field; they all go to the vehicle in the path. The imports and the moves are not reachable with a personal access token; `GET /costs` needs the `read` scope.

## Ledger accounts and imports

| Method | Path | Description |
|--------|------|-------------|
| GET | `/ledger/accounts` | List tracked ledger accounts with their current balance |
| POST | `/ledger/accounts` | Create a ledger account (`{name, bank, iban?, currency?}`, IBAN checksum validated, duplicate IBAN 409; JWT only) |
| GET | `/ledger/accounts/{id}` | Get ledger account details with the current balance |
| PUT | `/ledger/accounts/{id}` | Rename a ledger account (`{name, bank}`; IBAN and currency are fixed) |
| GET | `/ledger/accounts/{id}/delete-summary` | What deleting the account removes (transactions, imports, links, mapped bank accounts) |
| DELETE | `/ledger/accounts/{id}` | Delete a ledger account with its transactions and imports |
| GET | `/ledger/accounts/{id}/transactions` | List transactions for an account ([paged](#paging), [filters](#transaction-filters)), with the balance after and before the page (`pageBalance`, only in the default order) |
| POST | `/ledger/accounts/{id}/balance` | Set the account balance by hand (`{amountMinor, asOf?}`; JWT only) |
| DELETE | `/ledger/accounts/{id}/balance/{asOf}` | Delete a balance set by hand (JWT only) |
| GET | `/ledger/imports` | List ledger import batches |
| GET | `/ledger/imports/{id}/delete-summary` | What undoing the import removes: `transactions`, `references`, `transfers`, `emailOrders`, `reviewed`, `split` (JWT only) |
| DELETE | `/ledger/imports/{id}` | Undo a file import: its remaining transactions with their links, the balance it stored and the import itself, so the file can be imported again (transactions deleted on their own stay deleted); repeatable after an interruption; 409 `bank_sync_batch` for a bank sync; JWT only |
| POST | `/ledger/imports/preview` | Preview a ledger import file |
| POST | `/ledger/imports/{previewId}/commit` | Commit a previewed ledger import; after an interruption the same call continues where it stopped, for as long as the preview exists (15 minutes). 409 with a `code`: `import_running`, `import_incomplete` (an earlier import of this file stopped halfway, undo it first; also from the preview), `import_undone` |

## Bank connections

| Method | Path | Description |
|--------|------|-------------|
| GET | `/ledger/bank/aspsps` | Banks Enable Banking offers for `?country=DE` (JWT only) |
| GET | `/ledger/bank/connections` | Bank connections with account mapping and sync status (never the session) |
| POST | `/ledger/bank/connections/authorize` | Start a bank consent (`{aspspName, aspspCountry}` → `{url}`) |
| DELETE | `/ledger/bank/connections/{id}` | Disconnect a bank (`{remoteClosed}`) |
| PUT | `/ledger/bank/connections/{id}/accounts/{uid}` | Map a bank account to a ledger account (`{ledgerAccountId}`), also to change an existing mapping |
| DELETE | `/ledger/bank/connections/{id}/accounts/{uid}` | Unmap a bank account (not synced and not mapped by IBAN until it is mapped again) |
| POST | `/ledger/bank/connections/{id}/sync` | Sync a connection now (409 `sync_running` / `consent_expired`) |
| GET | `/ledger/bank/callback` | Public redirect target of the consent (state is the credential; answers `303` to the result page) |

## Transactions, categories and review

| Method | Path | Description |
|--------|------|-------------|
| GET | `/ledger/transactions` | List the transactions of all accounts, newest first ([paged](#paging), [filters](#transaction-filters); repeatable `accountId` to narrow to some accounts) |
| GET | `/ledger/review-queue` | Review queue for ledger transactions ([paged](#paging), newest first) |
| GET | `/ledger/transactions/{id}` | Get ledger transaction details |
| PUT | `/ledger/transactions/{id}` | Update note and links (`{note, links}`). The cross references stay as they are and have their own calls below; a body with `references`, as older versions accepted, is answered with 400 `invalid request body` and changes nothing |
| DELETE | `/ledger/transactions/{id}` | Delete one transaction with its links; it stays deleted, a later import or bank sync counts its row as a duplicate (JWT only) |
| POST | `/ledger/transactions/{id}/references` | Add one cross reference (`{type, targetId}`, type `purchase`, `contract`, `vehicle` or `cost`; idempotent, never removes anything; `links` scope) |
| DELETE | `/ledger/transactions/{id}/references/{type}/{targetId}` | Remove one cross reference and the link back from its target; answers the transaction, also when the reference was not there. Works while the target's module is disabled; not reachable with a personal access token |
| GET | `/ledger/transactions/{id}/transfer-candidates` | List matching internal transfer candidates |
| POST | `/ledger/transactions/{id}/transfer-link` | Link two transactions as an internal transfer |
| DELETE | `/ledger/transactions/{id}/transfer-link` | Explicitly unlink an internal transfer |
| POST | `/ledger/transactions/{id}/review` | Confirm or categorize a ledger transaction |
| PUT | `/ledger/transactions/{id}/splits` | Split a transaction into parts with their own category (empty list removes the split) |
| POST | `/ledger/transactions/review-batch` | Confirm up to 100 transactions with a category each (accept suggestions); per-item failures |
| POST | `/ledger/category-suggestions/run` | Ask the LLM for category suggestions now (409 without LLM or while a run is going) |
| GET | `/ledger/category-suggestions/status` | `{running}` for the current user |
| POST | `/ledger/recurring/run` | Detect recurring payments now and propose new groups as contract drafts (`{groups, created, skipped}`; 409 while a run is going, 403 `module_disabled` when contracts are disabled) |
| GET/POST | `/ledger/categories` | List / create ledger categories; the match words apply right away to the uncategorized transactions in the review queue |
| GET/PUT/DELETE | `/ledger/categories/{id}` | Ledger category CRUD; an update applies the match words like a create, removing one uncategorizes nothing |

Internal transfers are protected from accidental category assignment. To recategorize a linked transfer as a normal transaction, unlink it first. After every import Kontor links clear-cut transfers between your accounts by itself: two unreviewed transactions with opposite amounts on two of your accounts within three days that have no other possible match, and where one names the other account's IBAN or both show the same counterparty name. Reviewed transactions are left alone.

### Transaction filters

`GET /ledger/transactions` and `GET /ledger/accounts/{id}/transactions` take the same optional parameters. All given filters must match, and `total` counts the matches.

| Parameter | Meaning |
|-----------|---------|
| `categoryId` | Transactions of this category or one of its subcategories, also when only a split part is booked there. An unknown category matches nothing |
| `uncategorized` | `true`: transactions without a category, not counting internal transfers |
| `reviewStatus` | `needsReview` or `confirmed` |
| `dateFrom`, `dateTo` | Booking date range (`YYYY-MM-DD`, both inclusive) |
| `minAmount`, `maxAmount` | Range of the absolute amount in minor units (cents), both inclusive |
| `direction` | `in` (positive amounts) or `out` (negative amounts) |
| `q` | Text in counterparty, purpose or note, ignoring case |
| `sort` | `date` (default, newest first), `date_asc`, `amount` (largest absolute amount first), `amount_asc` or `counterparty` (no name last). Ties are ordered newest first |

An invalid value is a 400 that names the parameter. With a filter, `pageBalance` still gives the real account balance after the first and before the last listed transaction; with another `sort` than `date` it is left out.

## Ledger analysis

| Method | Path | Description |
|--------|------|-------------|
| GET | `/ledger/analysis/spending` | Monthly spending by category (`from`, `to`, optional `accountId`; `parentCategoryId` for the subcategories of one top-level category) |
| GET | `/ledger/analysis/cash-flow` | Monthly income, expenses and net result (`from`, `to`) |
| GET | `/ledger/analysis/ranking` | Top categories and counterparties by spending in the range (`from`, `to`) |
| GET | `/ledger/analysis/category-breakdown` | Spending of the range per top-level category and its direct subcategories, netted over the range (`from`, `to`) |
| GET | `/ledger/analysis/net-worth` | Net worth over time: month-end balances per account and in total, with the accounts left out (`from`, `to`) |

## Email accounts and orders

| Method | Path | Description |
|--------|------|-------------|
| GET/POST | `/ledger/email-accounts` | List / create ledger email accounts (every returned account has `mailboxActionsGivenUp`, the number of processed emails the mail server refused to move or delete five times; `security`: `tls` (default when omitted), `starttls` or `none`, 400 for anything else; `imapPort` 0 = 993 for `tls`, 143 otherwise; `folder`, the one scanned folder for orders and the Kontor inbox, and the action for its processed emails: `processedAction` `keep` (default), `move` or `delete`, `processedFolder` the move target, required for `move` and 400 when it equals `folder`; the former `draftsFolder`, `draftsProcessedAction`, `draftsProcessedFolder` and `preClassify` are unknown fields now, 400) |
| GET/PUT/DELETE | `/ledger/email-accounts/{emailAccountId}` | Ledger email account CRUD (fields as for create; changing host, port, username or folder, or moving `scanSince` earlier, scans the whole folder since `scanSince` again; these changes and a new `security` or password make the account due for the next scheduled scan) |
| POST | `/ledger/email-accounts/{emailAccountId}/mailbox-actions/retry` | Try the moves or deletes of processed emails again that the mail server refused, including the given-up ones (202 with the account; the mailbox work runs in the background) |
| POST | `/ledger/email-accounts/{emailAccountId}/test` | Test the configured IMAP connection; 502 `imap_login_failed` / `imap_login_disabled` (the server announces `LOGINDISABLED`, so the password is not sent) / `imap_starttls_unavailable` (`starttls` chosen, but the server does not offer or refuses STARTTLS) / `imap_folder_failed` / `imap_unavailable` with fixed texts (the mail server's answer is never returned) |
| POST | `/ledger/email-accounts/folders` | List the IMAP folders of a connection as entered in the account dialog (`{imapHost, imapPort, username, security, password?, accountId?}`; without a password the stored one of `accountId` is used) → `{folders}`. 409 `password_missing`, 502 `imap_login_failed` / `imap_login_disabled` / `imap_starttls_unavailable` / `imap_unavailable` |
| POST | `/ledger/email-accounts/{emailAccountId}/scan` | Start a background scan of the account's folder via IMAP with the LLM (202 with the scan status), routing each message by sender and subject to the order extraction, the draft classifier, both or neither and matching resulting orders to ledger transactions; a multipart upload of `.eml` files is processed within the request instead (200 with the result: `emailsScanned`, `ordersFound`, `ordersNew`, `ordersLinked`, `draftsCreated` (drafts proposed in the draft inbox), `routedOut` (messages the router skipped without reading the body), `warnings`, `orders`, `partial`, `skipped`). One IMAP scan reads up to 250 messages, oldest first; the next one continues after them. 409 when the LLM is off, no folder or password is set or a scan is already running |
| GET | `/ledger/email-accounts/{emailAccountId}/scan` | Status of the running or last scan of the account, kept across restarts: `state` (`idle` before the first scan, `running`, `done`, `partial`, `failed`), counts (`emailsScanned`, `ordersNew`, `ordersLinked`, `draftsCreated`, `routedOut`, `skipped`), `warnings`, `error` (`interrupted` when the server shut down), `more` (the folder has more messages, the next scan continues with them), `resumes` (the scheduler continues shortly) |
| GET | `/ledger/email-links/{entityType}/{entityId}` | Emails a contract, purchase or vehicle cost was created from (entityType `contract`, `purchase`, `cost`) |
| GET | `/ledger/email-orders` | List extracted email orders |
| GET | `/ledger/email-orders/{emailOrderId}` | Get extracted email order details |
| GET | `/ledger/email-orders/{emailOrderId}/candidates` | List unlinked outgoing transactions within the charge window derived from the order's merchant and payment method (`?afterDays=` widens it); for orders in another currency with `conversions` (the total per account currency at the ECB rate) or `unconvertedCurrencies`, and `amountComparable` per item |
| POST | `/ledger/email-orders/{emailOrderId}/link` | Manually link an email order to one or more ledger transactions |
| POST | `/ledger/email-orders/{emailOrderId}/reject` | Reject an extracted email order |

## Paperless documents

| Method | Path | Description |
|--------|------|-------------|
| GET/PUT/DELETE | `/paperless/config` | Paperless-ngx connection (per user; token stored encrypted). Deleting it keeps the document links and pipeline settings; `?purge=true` deletes them too |
| POST | `/paperless/config/test` | Test the paperless connection |
| GET | `/paperless/search` | Proxied paperless document search |
| GET | `/paperless/documents/{id}/thumb` | Proxied document thumbnail |
| GET | `/paperless/links/{entityType}` | All paperless document links of one entity type (for the list indicators) |
| GET/POST | `/paperless/links/{entityType}/{entityId}` | List / attach paperless document links (attach: 404 when the entity does not exist); deleting the entity deletes its links |
| DELETE | `/paperless/links/{entityType}/{entityId}/{documentId}` | Detach a document link |
| GET/PUT | `/paperless/pipeline` | Draft pipeline settings (on/off, inbox and done tag) |
| POST | `/paperless/pipeline/run` | Run the draft pipeline for the current user now |

## Drafts and quick add

| Method | Path | Description |
|--------|------|-------------|
| GET | `/drafts` | List drafts, newest first ([paged](#paging); `?status=pending` default, `accepted`, `rejected`, `all`; accepted and rejected drafts are deleted `DRAFTS_RETENTION` after the decision, 90 days by default) |
| GET | `/drafts/summary` | Number of pending and of all drafts (`{pending, total}`) |
| GET/PUT | `/drafts/{id}` | Get / edit a pending draft (type, target, input) |
| POST | `/drafts/{id}/accept` | Accept a draft after creating its entity yourself (links the source); the web UI saves the draft with `PUT` and uses `accept-batch` instead |
| POST | `/drafts/accept-batch` | Create the entries of up to 100 drafts and accept them (`{ids, baseUrl}` → one result per draft: `accepted`, `already_accepted` or `failed` with `code` and `error`; failed drafts stay pending; login only, no access token) |
| POST | `/drafts/{id}/reject` | Reject a draft |
| POST | `/quick-add` | Classify a typed note (JSON) or an uploaded PDF or image (`multipart/form-data`: `file`, optional `text`, `targetType`) into a proposed purchase, contract or vehicle cost (nothing stored) |
