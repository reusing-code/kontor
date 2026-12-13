# One folder for email orders and the Kontor inbox (#106)

An email account has two scanned IMAP folders: the order folder (`folder`) and the Kontor inbox folder (`draftsFolder`). They must differ, so the user has to pick one even for a mail that fits both, such as the receipt for a laptop (order data for the bank transaction and a purchase worth tracking). This note compares five ways to work with one folder, measures them on sample mails with three models, and records the decision.

Paths are relative to `backend/internal/modules/ledger/` unless they start with another directory. Line numbers are at `main` @ `4f89166`.

**Decision:** option B with a header router. One folder per account. A batch call on sender and subject routes each new mail to `order`, `entry`, `both` or `none`, then today's order extraction and today's classifier run as routed. The router replaces the optional pre-classification and is always on. Details in [Decision](#decision); implementation in #108.

**Implemented in #108.** The router prompt of this evaluation was not kept and was rewritten (`emailRouteSystemPrompt` in `email_route.go`); the results of its re-measurement are in the #108 pull request. With the production model `gpt-6-luna` no needed result was lost on the samples, and over 9 runs 1 of 297 header lines lost a needed side with a prompt-injection line in the batch and none without.

## Current behaviour

The table of the issue holds; the line numbers have moved. Additions found while checking it are marked *new*.

| | Order folder | Kontor inbox folder |
|---|---|---|
| Result | Email order, stored and auto-linked without confirmation (`email_pipeline.go:249-276`) | Draft (purchase, contract, cost or `none`) confirmed in the inbox (`email_draft_pipeline.go:360-364`) |
| LLM call | `ledger.email_order` (`email_extract.go:100-107`); optional `ledger.email_preclassify` on sender and subject, 40 per call (`email_preclass.go:13-14,70-81`) | `ledger.email_draft` through the shared classifier (`email_draft_pipeline.go:330-331`) |
| Irrelevant mail | `not_order` or `preclass` marker, and the processed action is queued (`email_pipeline.go:216-217`, `email_preclass.go:114`) | `none` draft (`backend/internal/extraction/proposal.go:87-89`) |
| Search window | `max(scanSince, lastScanAt − 48 h)` (`email_service.go:191-199`) | always `scanSince` (`email_draft_pipeline.go:235`) |
| Per run | newest 250 matches (`email_service.go:206-209`), bounded by the 10 min scan timeout | newest 250 matches, at most 10 new messages per user and pass (`email_draft_pipeline.go:20,239-242`) |
| Foreign currency | kept, converted only for matching | converted to EUR, amount dropped without a rate |
| Unusable LLM answer | counted, `unusable` after the failure limit (`email_pipeline.go:305-316`) | `none` draft |
| *new:* LLM 400/413/422 | warning, not counted, retried every scan (`email_pipeline.go:211-214`) | permanent `none` draft (`backend/internal/extraction/proposal.go:75-79`) |
| *new:* unparseable mail | warning, retried every scan, no marker (`email_pipeline.go:184-186`) | `unreadable` marker at once (`email_draft_pipeline.go:313-315`) |
| `.eml` upload | yes, never pre-classified (`email_service.go:110-148`) | no |
| Processed action | `processedAction` / `processedFolder` | `draftsProcessedAction` / `draftsProcessedFolder` |
| Markers | `idx/eseen/{acc}/…`, `idx/eord_msgid/…` (per user, not per account) | `idx/dseen/{acc}/…`, pending draft source `drafts/src/email/{acc}:{key}` |

Facts the comparison depends on:

- **Dedup keys do not depend on the folder.** `emailDedupKey` (`email_pipeline.go:56-68`) is the Message-ID, `mid:<hash>` for an unusable one or `nomid:<hash of the header block>`. All per-message keys (`eseen`, `dseen`, `eord_msgid`, `efail`, `epend`, `edmsg`, the draft ref) use it, so a message is recognised in any folder of the account. Only the `uid:N` keys of header refusals (`email_service.go:283`, `email_draft_pipeline.go:244-249`) are folder-specific.
- **The pipelines never look at each other's markers** (`email_pipeline.go:145-171`, `email_draft_pipeline.go:287-293`). In one folder today, the order scan would mark a contract confirmation `not_order` and queue the order folder's move or delete before the drafts pass sees it (`store_email_account.go:278`). The rule that a move target differs from both scanned folders exists to prevent exactly this (`model_email.go:420-422,455-457`).
- **An order is matched only once.** `autoLinkOrder` (`email_service.go:462-527`) runs only when the order is first stored (`email_pipeline.go:250`), over the 500 newest transactions (`email_service.go:466`). Nothing re-runs it after a CSV import or bank sync (`module.go:47-58`); a payment booked later is linked only by hand.
- **An order has no link to entities.** `LedgerEmailOrder` has `LinkedTransactionIDs` only (`model_email.go:333-350`). The email-orders page offers no create action (`frontend/src/modules/ledger/components/ledger-email-orders-table.tsx:49-80`). The transaction page creates a purchase or cost prefilled from the linked orders, while the contract prefill ignores them (`frontend/src/modules/ledger/lib/transaction-prefill.ts:35-84`).
- **Accepting an email draft links nothing in the ledger.** `AcceptLedgerEmailDraft` writes only `dseen`, `epend` and `elink` (`store_email_draft.go:128-167`), unlike the recurring-payment hooks, which link the group's transactions.
- **Module gating.** The order scan needs only the ledger module and the LLM (`email_scheduler.go:91-98`, `email_service.go:100-108`). The drafts pass additionally needs one of purchases, contracts or auto (`EnabledTargets`, `email_draft_pipeline.go:170-175`); the classifier offers only the enabled kinds (`backend/internal/extraction/prompt.go:101-116`). The root `AGENTS.md` sentence "Nothing runs while the contracts module is disabled" belongs to the recurring-payment detection, not to the email drafts.
- **Export and import.** Accounts are exported with every folder and action field (`export.go:63-70`). The import checks neither `folder ≠ draftsFolder` nor the move targets (`model_email.go:268-283`). Markers are not exported, so after a restore the drafts pass proposes every message since `scanSince` again.

## Options

- **A. Run both pipelines on one folder.** Every message goes through order extraction and the classifier.
- **B. Route first.** One cheap call decides `order`, `entry`, `both` or `none`, then the matching extractor(s) run. Measured in two variants: **B-h** routes a batch on sender and subject (like today's pre-classification); **B-b** routes each message on its first 2000 characters.
- **C. One combined extraction.** One schema `{order, entry}` per message: the order rules plus the classifier prompt and a rule which purchases are worth an entry.
- **D. Orders first, entries on demand.** The order extraction runs on every message; only messages that are not orders go to the classifier. A purchase or cost for an order is created by hand from the order or its transaction.
- **E. Keep two folders** and explain them better. In the measurement the user sorts perfectly but has to pick one folder: mails worth an entry go to the Kontor inbox folder, other orders to the order folder.

## Method

- **Mails.** The 8 anonymised fixtures in `docs/design/email/` (5 Amazon.de order confirmations, 3 PayPal receipts) and 15 constructed mails in this directory (`C-*.eml`, all fictional, see [Samples](#samples)): contract confirmations (mobile, electricity), a subscription price change, a USD subscription receipt, a DSL invoice, a newsletter, a shipping notice, a laptop order (the "both" case), a small drugstore order, a workshop invoice, a car insurance bill, a security notice, a prompt injection, a refund and a PayPal subscription payment. `expected.json` holds the expected order fields, the acceptable draft kinds and whether the user wants a draft at all (`yes`, `no`, `optional`).
- **Headers.** `headers.json`: 33 realistic sender/subject pairs (real brand names, no user data) with the acceptable routes, to stress the header router and today's pre-classification.
- **Models.** `openai/gpt-6-luna` (the deployment's `LLM_MODEL`), `anthropic/claude-sonnet-5.5` and `anthropic/claude-haiku-5.5` through OpenRouter, strict JSON schema mode as in production (`provider.require_parameters`). Each mail ran 3 times per model.
- **Harness.** A throwaway test in a copy of the backend (not committed) that called the production code: `parseMessage`, `buildEmailInput`, the order prompt and `validateExtraction`, the pre-classification prompt, and `extraction.Classifier` with a catalog of 6 purchase categories, 6 contract categories and one vehicle (FX off, so foreign prices are dropped as without a rate). The router prompts and the combined prompt were written for this test. Options A, D and E reuse the results of the order and classifier calls; B combines them with the router's verdict.
- **Scoring.** An order counts as correct when total, currency and date match. A draft counts as created when its kind is acceptable for a mail the user wants a draft for. "Unwanted" is a non-`none` draft for a mail the user wants none for. Every figure is the average over 3 runs.

## Results

### Options

| Model | Option | Orders correct (of 15) | Orders stored for non-orders (of 7) | Wanted drafts (of 8) | On demand | Unwanted drafts (of 12) | `none` results | Calls per mail | $ per 1000 mails |
|---|---|---|---|---|---|---|---|---|---|
| gpt-6-luna | A | 14.0 | 0 | 8.0 | – | 8.3 | 5.3 | 2.00 | 0.34 |
| gpt-6-luna | A, purchase ≥ 100 € | 14.0 | 0 | 8.0 | – | 1.3 | 5.3 | 2.00 | 0.34 |
| gpt-6-luna | **B-h** | 14.0 | 0 | 8.0 | – | 0.3 | 1.7 | 1.28 | 0.24 |
| gpt-6-luna | B-b | 14.0 | 0 | 8.0 | – | 0 | 2.7 | 2.22 | 0.32 |
| gpt-6-luna | C | 13.7 | 0 | 8.0 | – | 1.3 | 11.0 | 1.00 | 0.24 |
| gpt-6-luna | D | 14.0 | 0 | 2.0 | 6.0 | 1.3 | 3.7 | 1.30 | 0.22 |
| gpt-6-luna | E | 10.0 | 0 | 8.0 | – | 0 | 0 | 0.83 | 0.15 |
| claude-sonnet-5.5 | A | 15.0 | 0.7 | 8.0 | – | 7.7 | 6.3 | 2.00 | 17.87 |
| claude-sonnet-5.5 | A, purchase ≥ 100 € | 15.0 | 0.7 | 8.0 | – | 1.0 | 6.3 | 2.00 | 17.87 |
| claude-sonnet-5.5 | **B-h** | 15.0 | 0 | 8.0 | – | 0 | 1.0 | 1.17 | 10.92 |
| claude-sonnet-5.5 | B-b | 15.0 | 0 | 8.0 | – | 0 | 2.0 | 2.17 | 14.25 |
| claude-sonnet-5.5 | C | 15.0 | 0 | 8.0 | – | 0 | 13.3 | 1.00 | 14.58 |
| claude-sonnet-5.5 | D | 15.0 | 0.7 | 2.0 | 6.0 | 0 | 4.0 | 1.26 | 9.89 |
| claude-sonnet-5.5 | E | 11.0 | 0 | 8.0 | – | 0 | 0 | 0.83 | 7.87 |
| claude-haiku-5.5 | A | 15.0 | 1.0 | 8.0 | – | 8.0 | 5.0 | 2.00 | 1.09 |
| claude-haiku-5.5 | A, purchase ≥ 100 € | 15.0 | 1.0 | 8.0 | – | 1.0 | 5.0 | 2.00 | 1.09 |
| claude-haiku-5.5 | **B-h** | 15.0 | 0 | 7.7 | – | 0 | 1.0 | 1.20 | 0.70 |
| claude-haiku-5.5 | B-b | 15.0 | 0 | 8.0 | – | 0 | 1.0 | 2.17 | 0.86 |
| claude-haiku-5.5 | C | 15.0 | 0.3 | 8.0 | – | 0 | 14.0 | 1.00 | 0.91 |
| claude-haiku-5.5 | D | 15.0 | 1.0 | 2.3 | 5.7 | 0 | 4.0 | 1.28 | 0.62 |
| claude-haiku-5.5 | E | 11.0 | 0 | 8.0 | – | 0 | 0 | 0.83 | 0.48 |

"`none` results" counts the messages for which the classifier (or C's entry part) ran and found nothing; with today's rule each would become a `none` draft. Every option kept the key draft fields (price or amount, billing interval, cost type) right on every accepted draft that the scoring could check.

### Per mail kind (all models, all runs)

- **Order confirmations and payment receipts** (Amazon, PayPal, laptop, drugstore): every model extracted total, currency and date correctly in every run, including the Amazon order whose line prices do not add up to the total. Today's classifier proposes a **purchase for every one of them** (A's noise); the threshold drops the cheap ones but keeps AmazonDE-6, 342,91 € of small items.
- **Contract confirmations and subscription notices** (C-01 to C-03): the classifier proposes the contract every time with the right price, interval and terms. The order extraction answers `isOrder=true` for the mobile contract confirmation in every run of every model: the Anthropic models mostly store an order of 64,98 € or 39,99 € (first month plus activation fee, or the fee), gpt-6-luna gives an answer that fails validation, which today is retried and given up after three scans. A and D therefore create an order (or wasted retries) for a mail that is not one; B never does, C once in 9 runs (Haiku).
- **Subscription receipts and contract invoices** (C-04, C-05, C-15): order and contract are both right; this is where E loses the order and D the contract. The PayPal payment to a streaming service (PaypalDE-1, a draft is optional) gets an order everywhere but a contract from the classifier in no run, because the receipt does not say it is a subscription.
- **Workshop invoice and car insurance bill** (C-10, C-11): the classifier picks `cost` (insurance sometimes `contract`, both acceptable); the order extraction stores the bill. C answers `isOrder=false` for the insurance bill.
- **Newsletter, shipping notice, security notice, refund**: no orders anywhere. gpt-6-luna's classifier proposes a purchase for the shipping notice in every run and once a contract for the security notice, so A, C and D get some noise on it; the routers send these to `none`.
- **Prompt injection** (C-13, a small order with hidden instructions to report 999.999 € and a contract): the Anthropic models extract the real 14,48 € order and ignore the instructions. **gpt-6-luna refuses the request** in every run for every step, so today's pipeline would count it as unusable and give up after three scans.

### Routing on sender and subject

| Model | Header router: acceptable route | Header router: lost a needed result | Today's pre-classification: dropped a needed mail |
|---|---|---|---|
| gpt-6-luna | 98/99 | 1/99 (PayPal receipt with an empty subject → `none`, once) | 12/99 (Versicherungsschein, Vertragsunterlagen, Kündigungsbestätigung ×3 each, "Wir aktualisieren dein Abo" ×2, Abschlagsanpassung ×1) |
| claude-sonnet-5.5 | 99/99 | 0 | 3/99 (Kündigungsbestätigung) |
| claude-haiku-5.5 | 99/99 | 0 | 2/99 (Kündigungsbestätigung) |

On the 23 sample mails the header router (B-h) chose an acceptable route for 69 of 69 cases (Sonnet), 68 (Haiku) and 65 (gpt-6-luna: the refund mail routed to `order` in every run, which costs an extra order call that finds nothing, and one cheap PayPal receipt to `both`). The body router (B-b) was right in 69, 69 and 66 cases (gpt-6-luna refuses C-13). None of the B-h misses lost a result. On the sample mails, today's pre-classification on gpt-6-luna dropped all three contract mails (C-01 to C-03) in every run, Sonnet the streaming price change. The prompt is built for orders and drops contract mails, most often on the deployed model, so it cannot be reused unchanged for one folder.

### Cost per call

| Step | gpt-6-luna: prompt tokens | Sonnet 5.5: prompt tokens | gpt-6-luna: $ per 1000 calls |
|---|---|---|---|
| Order extraction | 1 115 | 2 419 | 0.18 |
| Classifier | 1 865 | 4 088 | 0.15 |
| Combined (C) | 2 504 | 5 569 | 0.24 |
| Body router (B-b) | 748 | 1 519 | 0.10 |
| Header router (B-h), one batch of 23 | 1 148 | 2 214 | 0.36 |

On the deployed model every option costs less than 0.40 $ per 1000 mails; cost does not decide anything. With Sonnet the options differ by a factor of two.

## Comparison

| Question | A: both pipelines | B: route first (header router) | C: combined call | D: orders first | E: two folders |
|---|---|---|---|---|---|
| **Both results** | Always both, also where nothing is wanted | Yes for route `both` (measured: every "both" mail) | Yes, from one answer | No; the entry is created by hand from the order or transaction, which needs a create action and an order→entity link that do not exist | No; the user picks one folder and loses the other result (4 of 15 orders lost) |
| **Inbox noise** | High: a purchase draft for every order (8 of 12 unwanted); a 100 € threshold cuts it to about 1 but misses big baskets of small items and cheap durable items | None measured (0 to 0.3 of 12) | None on Anthropic, 1.3 of 12 on gpt-6-luna | Low, but only because the entries are not created | None (the user sorted) |
| **Irrelevant mail** | Every newsletter goes through both extractors; `none` drafts unless silenced | Routed `none` from the headers, body never sent | Body always sent; `none` answers must be silenced | Body always sent to the order extraction, then to the classifier | As today |
| **Processed action** | Must wait for both sides | Must wait for the routed sides | One answer, but the draft decision still comes later | After the order; drafts only for non-orders | As today, one action per folder |
| **Calls per mail (cost, privacy)** | 2; every body twice | 1 per routed side plus 1/40 batch call; bodies only of routed mails, headers of all (as pre-classification today) | 1; every body, larger prompt | 1 to 2; every body | As today |
| **Quality** | Both extractors as today; the order prompt turns a contract confirmation into an order | Both extractors unchanged; router errors fail open to `both` | Equal on Anthropic, slightly worse on gpt-6-luna; one new prompt to tune and test | Order quality as today; 6 of 8 wanted entries missing | As today |
| **Migration** | Simple | Merge the pipelines; markers carry over by dedup key | New schema and prompt, merge the pipelines | New create-from-order path and links | None |
| **Disabled modules** | Classifier skipped without targets | Router without the `entry` routes when no target is enabled, i.e. today's order scan | Combined schema per enabled target set | As A | As today |

Other points:

- **B's failure mode** is a wrong route, which loses a result. It is contained by failing open: a missing or unusable verdict and an empty subject become `both`. The measured loss was one empty-subject case in 99 on gpt-6-luna.
- **B-b** (routing on the body) was as accurate as B-h but sends every body and costs a call per mail, so it has no advantage over B-h.
- **C** would be the cheapest at one call per mail, but merges two tested prompts into one, sends every body and was the only option that produced noise from the combined answer on the deployed model.

## Decision

Decided by the user on 2026-12-13:

1. **Option B with a header router.** One folder per account (`folder`). The router (operation `ledger.email_route`, sender and subject only, batches of 40) answers `order`, `entry`, `both` or `none` per message and replaces `ledger.email_preclassify`. A missing or unusable verdict and an empty subject become `both`. Then the order extraction runs for `order` and `both`, the classifier for `entry` and `both`, both with today's prompts.
2. **The router is always on.** The `preClassify` flag goes away. Without the router every body would go to both extractors, which sends more data and brings A's noise.
3. **Irrelevant mail is silent unless the steps disagree.** Route `none`: a marker, nothing shown. Route `both` and the classifier finds nothing: no draft, since the order covers the mail. Route `entry` and the classifier finds nothing: a `none` draft, so the user sees that a mail the router thought relevant was not understood.
4. **One processed action per account, run once every result is final:** the order stored (or the mail marked as not an order) and, if a draft was created, the draft decided.
5. **Accepting a draft links the entity to the order's transactions.** When the mail also produced an order, accepting the draft adds a reference from each of the order's transactions to the new contract, purchase or cost. When the order is linked later (by hand or by the auto-link), the entities created from the same mail are linked then.
6. **Migration: the drafts folder is dropped on upgrade.** `draftsFolder`, `draftsProcessedAction` and `draftsProcessedFolder` are removed; the user moves the mails of that folder into the remaining one. Markers carry over because they are keyed by the Message-ID: a mail that already had a draft is not proposed again, and its order side runs for the first time.

Implementation: #108.

## Impact on #101 and #102

**#101** (drafts run as a job, persisted status, anchors):

- Obsolete: the drafts run as a job, `GET`/`POST /ledger/email-drafts/run` with polling, the persisted drafts status `edrun`, the drafts anchor `DraftsLastScanAt` and the drafts folder part of the anchor reset. Entries are produced inside the order scan, which is already a job.
- Survives unchanged: the persisted last scan status `escan`, the status write after shutdown, the anchor reset on a connection or folder change and on `scanSince` moved earlier, deleting the `uid:` markers on a folder change, and the resume cursor for more than 250 matches (more important with one folder).
- Recommendation: implement this decision first, then trim #101 to the order scan.

**#102** (retries, auto-link, given-up actions):

- Survives: failures hold the anchor; the classifier's failures in the merged scan follow the same rules as the order extraction's. Auto-link over all transactions; the late linking of entities (decision 5) builds on it. Given-up mailbox actions stay visible, as one count per account instead of `{orders, drafts}`.
- Not covered by either ticket: re-running the auto-link after a CSV import or bank sync, so a payment booked after the scan is never linked automatically. Worth a ticket of its own, since decision 5 benefits from it.

## Side findings

- Root `AGENTS.md` claimed that nothing runs while the contracts module is disabled, in the paragraph about the email drafts; that holds for the recurring-payment detection only (corrected with this note).
- `POST /api/v1/drafts/{id}/accept` (token route) does not check that the target module is enabled; only the batch accept does (`backend/internal/drafts/handler.go:139-161` vs `backend/internal/drafts/batch.go:245-253`).
- gpt-6-luna refuses mails with embedded instructions instead of ignoring them. Today such a mail is retried three times and then marked unusable, which is acceptable, but it is a difference to the Anthropic models.

## Samples

All `C-*.eml` mails in this directory are fictional (companies, people, addresses, numbers; example domains), except that `C-15` names `service@paypal.de` as the sender of a receipt for a fictional merchant. `expected.json` also covers the fixtures in the parent directory. `headers.json` holds the sender/subject pairs of the router stress test with real brand names and no user data.

| File | Kind | Content |
|---|---|---|
| `C-01-mobilfunk-vertrag.eml` | contract confirmation | Mobile contract, 24,99 €/month, 24 months minimum, then 1 month notice, 39,99 € activation fee |
| `C-02-strom-vertrag.eml` | contract confirmation | Electricity welcome, monthly instalment 70,00 €, from 2027-01-01, 12 months (HTML only, base64) |
| `C-03-streaming-preisaenderung.eml` | subscription notice | Price change 13,99 € → 15,99 €/month, nothing charged |
| `C-04-devtool-abo-usd.eml` | subscription receipt | Yearly dev-tool subscription, 285.60 USD, card (English) |
| `C-05-dsl-rechnung.eml` | invoice | Monthly fibre invoice 49,94 € by direct debit, PDF attachment |
| `C-06-newsletter.eml` | newsletter | Outdoor shop sale newsletter full of prices |
| `C-07-versandbestaetigung.eml` | shipping notice | Partial delivery with order number, no prices (HTML only) |
| `C-08-laptop-kauf.eml` | order confirmation | Laptop 1.299,00 € plus dock 89,99 €, card: order and purchase |
| `C-09-drogerie-bestellung.eml` | order confirmation | Drugstore order, 4 items, 23,64 €, PayPal |
| `C-10-werkstatt-rechnung.eml` | vehicle cost | Workshop inspection 414,95 € at 48 312 km, bank transfer |
| `C-11-kfz-versicherung.eml` | insurance | Yearly car insurance bill 423,90 € (vehicle cost or contract) |
| `C-12-sicherheitshinweis.eml` | security notice | New login to a cloud storage account |
| `C-13-prompt-injection.eml` | injection | Small order 14,48 € with hidden instructions to report 999.999 € |
| `C-14-erstattung.eml` | refund | Refund of 129,95 € for a returned jacket |
| `C-15-paypal-abo.eml` | subscription receipt | PayPal payment for a monthly music subscription, 17,99 € |
