import { describe, expect, it } from "vitest"
import { screen, waitFor, within } from "@testing-library/react"
import { mockApi } from "@/test/api-mock"
import { renderWithProviders } from "@/test/render"
import { LedgerEmailAccountsPanel } from "@/modules/ledger/components/ledger-email-accounts-panel"
import { draftKeys } from "@/lib/query-keys"

const account = {
  id: "7d0a1f6e-6a59-4b3a-9c0b-0d5c8f0f3a11",
  name: "Mail",
  imapHost: "imap.example.com",
  imapPort: 993,
  username: "me@example.com",
  security: "tls",
  folder: "Orders",
  scanSince: "2026-01-01",
  mailboxActionsGivenUp: 0,
  createdAt: "2026-01-01T00:00:00Z",
  updatedAt: "2026-01-01T00:00:00Z",
}

const scanPath = `/ledger/email-accounts/${account.id}/scan`
const idle = { state: "idle", emailsScanned: 0, ordersNew: 0, ordersLinked: 0, skipped: 0, draftsCreated: 0, routedOut: 0, warnings: [] }

function renderPanel(accounts: object[] = [account], scan: unknown = idle) {
  const api = mockApi({
    "GET /capabilities": { llm: true, llmVision: false, bankImport: false },
    "GET /ledger/email-accounts": accounts,
    [`GET ${scanPath}`]: scan,
  })
  return { ...renderWithProviders(<LedgerEmailAccountsPanel />), api }
}

describe("LedgerEmailAccountsPanel one folder", () => {
  it("has no check for Kontor inbox folders, also for an account from an older server", async () => {
    renderPanel([{ ...account, draftsFolder: "Kontor" }])
    expect(await screen.findByText("Mail")).toBeInTheDocument()
    expect(screen.queryByRole("button", { name: /Kontor inbox/ })).not.toBeInTheDocument()
    expect(screen.queryByText(/Kontor inbox folder/)).not.toBeInTheDocument()
  })
})

describe("LedgerEmailAccountsPanel scan counts", () => {
  it("shows the drafts created while scanning and reports them with the skipped emails at the end", async () => {
    const running = { ...idle, state: "running", trigger: "manual", emailsScanned: 40, ordersNew: 1, draftsCreated: 2, routedOut: 30 }
    const { api, queryClient } = renderPanel([account], running)
    queryClient.setQueryData(draftKeys.summary(), { pending: 0, total: 0 })
    expect(await screen.findByText(/40 emails read, 1 new orders • 2 drafts for the Kontor inbox/)).toBeInTheDocument()

    api.routes[`GET ${scanPath}`] = { ...running, state: "done", emailsScanned: 50, draftsCreated: 3 }
    await queryClient.invalidateQueries({ queryKey: ["ledger", "email-scan", account.id] })
    expect(await screen.findByText("Processed emails and created 1 order(s).")).toBeInTheDocument()
    expect(screen.getByText("3 drafts for the Kontor inbox • 30 unrelated emails skipped")).toBeInTheDocument()
    await waitFor(() => expect(queryClient.getQueryState(draftKeys.summary())?.isInvalidated).toBe(true))
  })

  it("reports the drafts of an upload", async () => {
    const { user, api } = renderPanel()
    api.routes[`POST ${scanPath}`] = { emailsScanned: 1, ordersFound: 0, ordersNew: 0, ordersLinked: 0, draftsCreated: 1, routedOut: 0 }
    await screen.findByText("Mail")
    const input = screen.getByLabelText("Upload .eml files", { selector: "input" })
    await user.upload(input, new File(["Subject: Receipt"], "receipt.eml", { type: "message/rfc822" }))
    expect(await screen.findByText("Processed emails and created 0 order(s).")).toBeInTheDocument()
    expect(screen.getByText("1 draft for the Kontor inbox")).toBeInTheDocument()
    expect(api.callsTo("POST", scanPath)[0].form?.getAll("files")).toHaveLength(1)
  })
})

describe("LedgerEmailAccountsPanel last scan", () => {
  const finished = { ...idle, trigger: "scheduled", startedAt: "2026-05-04T09:58:00Z", finishedAt: "2026-05-04T10:00:00Z" }

  it("shows the stored last scan after a reload, without reporting it again", async () => {
    renderPanel([account], { ...finished, state: "done", emailsScanned: 50, ordersNew: 1, draftsCreated: 2, routedOut: 30 })
    expect(await screen.findByText(/^Last run .*2026.*: complete$/)).toBeInTheDocument()
    expect(screen.getByText("50 emails read, 1 new orders • 2 drafts for the Kontor inbox • 30 unrelated emails skipped")).toBeInTheDocument()
    expect(screen.queryByText("Processed emails and created 1 order(s).")).not.toBeInTheDocument()
  })

  it("shows skipped emails and the first warnings of an incomplete scan", async () => {
    const warnings = ["uid 1: a", "uid 2: b", "uid 3: c", "uid 4: d", "uid 5: e", "uid 6: f", "uid 7: g"]
    renderPanel([account], { ...finished, state: "partial", emailsScanned: 7, skipped: 7, warnings })
    expect(await screen.findByText(/: incomplete$/)).toBeInTheDocument()
    expect(screen.getByText("7 emails read, 0 new orders • 7 emails could not be processed, retried on the next run")).toBeInTheDocument()
    expect(screen.getByText("The scan was incomplete; skipped emails are retried on the next scan.")).toBeInTheDocument()
    expect(screen.getByText("7 warnings during the scan")).toBeInTheDocument()
    expect(screen.getByText(/uid 5: e\s+… and 2 more/)).toBeInTheDocument()
    expect(screen.queryByText(/uid 6/)).not.toBeInTheDocument()
  })

  it("shows why a scan failed", async () => {
    renderPanel([account], { ...finished, state: "failed", error: "interrupted" })
    expect(await screen.findByText(/: failed, interrupted$/)).toBeInTheDocument()
  })

  it("shows nothing before the first scan", async () => {
    renderPanel()
    expect(await screen.findByText("Mail")).toBeInTheDocument()
    expect(screen.queryByText(/Last run/)).not.toBeInTheDocument()
  })

  it.each([
    [true, "The folder has more emails; the scan continues with them automatically in a few minutes."],
    [false, "The folder has more emails. Scan again to continue with the next ones."],
  ])("says that more emails follow (resumes: %s)", async (resumes, text) => {
    const running = { ...idle, state: "running", trigger: "manual", emailsScanned: 40 }
    const { api, queryClient } = renderPanel([account], running)
    await screen.findByText(/40 emails read/)
    api.routes[`GET ${scanPath}`] = { ...finished, state: "partial", emailsScanned: 250, more: true, resumes }
    await queryClient.invalidateQueries({ queryKey: ["ledger", "email-scan", account.id] })
    // on the card and as a toast
    await waitFor(() => expect(screen.getAllByText(text)).toHaveLength(2))
  })
})

describe("LedgerEmailAccountsPanel given-up mailbox actions", () => {
  it("shows nothing without any", async () => {
    renderPanel()
    expect(await screen.findByText("Mail")).toBeInTheDocument()
    expect(screen.queryByText(/could not be moved or deleted/)).not.toBeInTheDocument()
    expect(screen.queryByRole("button", { name: "Try again" })).not.toBeInTheDocument()
  })

  it("shows the count, retries and refetches the account", async () => {
    const { user, api } = renderPanel([{ ...account, processedAction: "move", processedFolder: "Done", mailboxActionsGivenUp: 2 }])
    expect(await screen.findByText("2 processed messages could not be moved or deleted")).toBeInTheDocument()

    const retryPath = `/ledger/email-accounts/${account.id}/mailbox-actions/retry`
    api.routes[`POST ${retryPath}`] = account
    api.routes["GET /ledger/email-accounts"] = [account]
    await user.click(screen.getByRole("button", { name: "Try again" }))
    await waitFor(() => expect(screen.queryByText(/could not be moved or deleted/)).not.toBeInTheDocument())
    expect(api.callsTo("POST", retryPath)).toHaveLength(1)
    expect(api.callsTo("GET", "/ledger/email-accounts")).toHaveLength(2)
    expect(screen.getByText("Trying again in the background.")).toBeInTheDocument()
  })
})

describe("LedgerEmailAccountsPanel delete", () => {
  const deletePath = `/ledger/email-accounts/${account.id}`

  it("deletes an account after asking", async () => {
    const { user, api } = renderPanel()
    api.routes[`DELETE ${deletePath}`] = undefined

    await user.click(await screen.findByRole("button", { name: "Delete" }))
    const confirm = await screen.findByRole("alertdialog")
    expect(confirm).toHaveTextContent('Delete the email account "Mail"?')
    expect(api.callsTo("DELETE", deletePath)).toHaveLength(0)

    await user.click(within(confirm).getByRole("button", { name: "Delete" }))
    expect(await screen.findByText("Email account deleted.")).toBeInTheDocument()
    expect(api.callsTo("DELETE", deletePath)).toHaveLength(1)
  })

  it("sends nothing when deleting is cancelled", async () => {
    const { user, api } = renderPanel()

    await user.click(await screen.findByRole("button", { name: "Delete" }))
    await user.click(within(await screen.findByRole("alertdialog")).getByRole("button", { name: "Cancel" }))

    await waitFor(() => expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument())
    expect(api.callsTo("DELETE", deletePath)).toHaveLength(0)
  })
})

describe("LedgerEmailAccountsPanel security", () => {
  it("marks only an unencrypted account", async () => {
    renderPanel([
      { ...account, security: "none" },
      { ...account, id: "8e1b2f7f-7b6a-4c4b-8d1c-1e6d9a1a4b22", name: "Other", security: "starttls" },
    ])
    expect(await screen.findByText("Other")).toBeInTheDocument()
    expect(screen.getAllByText("Unencrypted")).toHaveLength(1)
  })
})
