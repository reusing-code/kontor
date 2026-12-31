import { useId, useState, type SyntheticEvent } from "react"
import { useTranslation } from "react-i18next"
import { toast } from "sonner"
import { ExternalLink, Save } from "lucide-react"
import { useUpdateLedgerTransactionDetails } from "@/modules/ledger/hooks/use-ledger-transactions"
import type { LedgerTransaction } from "@/modules/ledger/types"
import { Button } from "@/components/ui/button"
import { Label } from "@/components/ui/label"
import { Textarea } from "@/components/ui/textarea"

const parseLinks = (text: string) => text.split("\n").map((value) => value.trim()).filter(Boolean)

// The free text of a transaction with its own Save. A draft is null until the
// user types, so a refetch shows the stored text and never overwrites typed
// text.
export function LedgerTransactionNoteForm({ transaction }: { transaction: LedgerTransaction }) {
  const { t } = useTranslation()
  const id = useId()
  const updateDetails = useUpdateLedgerTransactionDetails()
  const [noteDraft, setNoteDraft] = useState<string | null>(null)
  const [linksDraft, setLinksDraft] = useState<string | null>(null)

  const storedNote = transaction.note ?? ""
  const storedLinks = (transaction.links ?? []).join("\n")
  const note = (noteDraft ?? storedNote).trim()
  const links = parseLinks(linksDraft ?? storedLinks)
  const dirty = note !== storedNote.trim() || links.join("\n") !== storedLinks

  function handleSubmit(event: SyntheticEvent) {
    event.preventDefault()
    updateDetails.mutate({ id: transaction.id, data: { note, links } }, {
      onSuccess: () => {
        toast.success(t("ledger.transactionDetailsSaved"))
        // Text typed while the save was running stays unsaved.
        setNoteDraft((current) => (current === noteDraft ? null : current))
        setLinksDraft((current) => (current === linksDraft ? null : current))
      },
    })
  }

  return (
    <form onSubmit={handleSubmit} className="space-y-4">
      <div className="space-y-2">
        <Label htmlFor={`${id}-note`}>{t("ledger.note")}</Label>
        <Textarea id={`${id}-note`} value={noteDraft ?? storedNote} onChange={(event) => setNoteDraft(event.target.value)} rows={5} />
      </div>

      <div className="space-y-2">
        <Label htmlFor={`${id}-links`}>{t("ledger.links")}</Label>
        <Textarea
          id={`${id}-links`}
          value={linksDraft ?? storedLinks}
          onChange={(event) => setLinksDraft(event.target.value)}
          rows={4}
          placeholder="https://example.com/document.pdf"
        />
        <div className="space-y-2">
          {(transaction.links ?? []).map((link) => (
            <a key={link} href={link} target="_blank" rel="noreferrer" className="flex items-center gap-2 text-sm text-primary hover:underline break-all">
              <ExternalLink className="h-4 w-4" />
              {link}
            </a>
          ))}
        </div>
      </div>

      <div className="flex items-center justify-end gap-3">
        {dirty && <output className="text-sm text-muted-foreground">{t("ledger.unsavedChanges")}</output>}
        <Button type="submit" disabled={!dirty || updateDetails.isPending}>
          <Save className="mr-2 h-4 w-4" />
          {t("common.save")}
        </Button>
      </div>
    </form>
  )
}
