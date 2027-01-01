# Integrations and import workflows

Contracts, purchases, vehicles, CSV imports, and ledger analysis work without an external service. Choose an integration based on what you want to bring into Kontor.

## Bank statements and recurring payments

Import a DKB or comdirect CSV for your transaction history. The preview shows the balance if the file includes one. For automatic updates, [connect a bank through Enable Banking](bank-import.md) **after** importing CSV history so the sync can recognize transactions you already have.

The review queue groups payments by counterparty and proposed category. Accept a group together, split a payment across categories, or link transfers between your accounts so they don’t count as spending. Kontor automatically links unambiguous transfer pairs. Account balances can also be set by hand; a drift warning indicates that two reported balances don’t agree with the transactions between them.

After an import, Kontor looks for outgoing EUR payments to the same counterparty on a monthly, quarterly, or yearly schedule. It tolerates small changes in price (10% or €1, whichever is larger). A match becomes a proposed contract in the inbox; choose its category and accept to link the payments. A rejected group isn’t proposed again. This detection uses rules and needs no model.

## Paperless-ngx and receipts

Set `ENCRYPTION_KEY` on the server, then connect your paperless-ngx URL and API token in **Settings**. Search your archive from Kontor and attach documents to entries. Kontor stores the link and writes a back-link to the document’s **Kontor** URL field. A paperclip in lists shows which entries have documents. Manual attachment works without an LLM.

Removing the connection keeps the document links, and they work again once you connect the same paperless-ngx. Tick the option in the dialog to delete them and the draft pipeline settings as well. Neither changes anything in paperless: the **Kontor** field and the tags stay on the documents.

With an LLM configured, enable the draft pipeline in Settings and tag a document `kontor-inbox` in paperless. Kontor reads its OCR text and proposes a purchase, contract, or vehicle cost. Accepting creates the entry, links the document, and replaces the inbox tag with `kontor`; rejecting removes the inbox tag. Both tag names are configurable. The server checks every `PAPERLESS_PIPELINE_INTERVAL` (default `15m`; `0` disables polling).

In the inbox, review one draft in a prefilled form or select several to accept as they are. A draft that fails validation stays pending with its reason; retrying an accept doesn’t duplicate entries. Accepted and rejected drafts are deleted after 90 days (`DRAFTS_RETENTION`).

## Optional language model

Set `LLM_BASE_URL` and `LLM_MODEL` for an OpenAI-compatible endpoint. `LLM_API_KEY` is optional; `LLM_TIMEOUT` defaults to `60s`. The endpoint is shared across users. Leave `LLM_BASE_URL` unset to keep model-backed features off. Prompts and responses aren’t logged.

- **Quick add:** Press Ctrl/Cmd+K and type a note or attach an invoice. Kontor suggests a prefilled purchase, contract, or vehicle cost. PDFs need a text layer; photos (JPEG, PNG, WebP) require `LLM_VISION_MODEL` on the same endpoint. Files are limited to 10 MiB. Kontor never stores the attachment and only creates the entry when you save it.
- **Category suggestions:** After an import, matching rules run first. For the remaining uncategorized payments, the model sees the date, amount, counterparty, purpose, category tree, and a few reviewed examples. Accept suggestions in the review queue and optionally save a match word as a rule. `LEDGER_SUGGEST_BATCH_SIZE` defaults to `25` and `LEDGER_SUGGEST_MAX_PER_RUN` to `100`.
- **Foreign currencies:** Extracted entries use EUR. Kontor looks up the ECB reference rate via the Frankfurter API and keeps the original amount in the comments. Without a rate it leaves the amount empty. `FX_RATES_URL` selects the endpoint (`off` disables it). Email orders keep their original currency.

## Email orders and drafts

With `ENCRYPTION_KEY` and the LLM configured, add an IMAP account under **Ledger → Email accounts** and choose one folder (or Gmail label) for it. Put everything with money in it there: order confirmations, receipts, invoices, contract confirmations and subscription notices. You can also upload `.eml` files; they are handled like scanned mail.

Per message a router first looks at the sender and subject only and decides what runs:

| Route | What happens |
| --- | --- |
| Order | Kontor extracts the merchant, items, total, date, payment method, and order ID, then looks for the corresponding bank payment. For a payment in another currency, it links automatically only if exactly one candidate is within 5% of the converted total. |
| Entry | The mail becomes a draft in the Kontor inbox (contract, purchase or vehicle cost, or an unclassified draft when nothing fits). An accepted entry links to its source email; a rejected message is remembered and won't be proposed again. |
| Both | Both of the above, e.g. a laptop receipt or the invoice of a subscription. If the classifier finds nothing worth an entry, only the order remains. |
| None | Newsletters, shipping notices and other unrelated mail: the body is never downloaded or sent to the model. |

When unsure, or when the model gives no usable answer, the router picks both. Without an enabled purchases, contracts or auto module only the order side runs. When you accept a draft from a mail whose order is linked to bank payments, the new contract, purchase or cost is linked to those payments, also if the order gets linked later.

**Encryption:** choose TLS (port 993, the default), STARTTLS (port 143) or none. With STARTTLS Kontor upgrades the connection before it logs in and fails if the server doesn't offer STARTTLS; it never falls back to clear text. "None" sends the password and every email unencrypted, so use it only for a mail server or bridge on your own network; the dialog warns about it and the account shows an "Unencrypted" badge. A server that announces `LOGINDISABLED` is never sent the password. Leave the port empty for the default of the chosen mode.

The router sends only senders and subjects, in batches of 40. For extraction, only the sender, subject, date, and text body from the chosen folder go to the model. Known messages are skipped; a message whose order was stored but whose draft failed is retried for the draft only. Scans run on demand or every `LEDGER_EMAIL_SCAN_INTERVAL` (default `6h`); a timed-out scan or one interrupted by repeated LLM failures resumes after about five minutes with scheduling enabled. A scan reads up to 250 mails, oldest first; when the folder has more, the next scan continues after them, also after about five minutes. A mail you move into the folder later is found as well, however old it is, as long as it arrived on or after the start date. Changing the server, username or folder, or choosing an earlier start date, scans again from the start date; mails Kontor already knows are skipped. A mail that could not be processed is tried again on every run until it works. After `LEDGER_EMAIL_MAX_EXTRACTION_FAILURES` unusable answers (default `3`) its order is given up, and a mail that cannot be read that often is ignored. When the LLM server rejects the requests themselves, e.g. because of a wrong `LLM_MODEL`, nothing is given up: the scan says "LLM requests were rejected; check the LLM configuration" and the mails are processed once it is fixed.

**Processed messages stay in the mailbox by default.** The account can instead move or delete a message once every result of it is final: the order stored or the message found not to be an order, and a draft from it accepted or rejected. A message the router skipped counts as final right away. The move target must be another folder. Delete uses the mail server’s trash when available; without a trash folder it can permanently delete the message. The change applies only going forward. Uploaded files and messages Kontor could not handle (too large, unreadable, or repeatedly unusable for the model) are untouched. A failed mailbox action is retried up to five times and doesn’t undo the result in Kontor. After that the account shows how many messages could not be moved or deleted, with a button to try again, for example once the target folder exists.

**Upgrading from two folders:** earlier versions had a separate optional Kontor inbox folder. It is no longer scanned and is dropped from the account (an import of an older export warns about it). Move its mails into the account's folder. Decisions carry over: a mail whose draft was already accepted or rejected is not proposed again and only gets its order side, and pending drafts can still be accepted or rejected; once the decision is made and the mail was scanned in its new folder, the account's action applies to it.

## Agent access

An MCP client can search your data, propose entries for the inbox, or link existing records. See [MCP setup and token scopes](mcp.md) for client examples and the difference between MCP and REST permissions.
