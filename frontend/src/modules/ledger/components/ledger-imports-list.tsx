import { useMemo, useState } from "react"
import { formatDate } from "@/lib/format"
import { useTranslation } from "react-i18next"
import { Undo2 } from "lucide-react"
import type { LedgerAccount, LedgerImportBatch } from "@/modules/ledger/types"
import { formatSourceType } from "@/modules/ledger/lib/ledger-utils"
import { LedgerImportUndoDialog } from "@/modules/ledger/components/ledger-import-undo-dialog"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card"
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table"

interface LedgerImportsListProps {
  imports: LedgerImportBatch[]
  accounts: LedgerAccount[]
}

export function LedgerImportsList({ imports, accounts }: LedgerImportsListProps) {
  const { t } = useTranslation()
  const accountNameById = useMemo(
    () => new Map(accounts.map((account) => [account.id, account.name])),
    [accounts],
  )
  const [undoing, setUndoing] = useState<LedgerImportBatch>()
  const [confirming, setConfirming] = useState(false)
  const accountName = (id: string) => accountNameById.get(id) ?? id

  return (
    <Card>
      <CardHeader>
        <CardTitle>{t("ledger.importHistory")}</CardTitle>
      </CardHeader>
      <CardContent>
        {imports.length === 0 ? (
          <p className="text-sm text-muted-foreground">{t("ledger.noImports")}</p>
        ) : (
          <div className="overflow-x-auto rounded-md border">
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>{t("ledger.date")}</TableHead>
                  <TableHead>{t("ledger.sourceType")}</TableHead>
                  <TableHead>{t("ledger.file")}</TableHead>
                  <TableHead>{t("ledger.account")}</TableHead>
                  <TableHead>{t("ledger.importedRows")}</TableHead>
                  <TableHead>{t("ledger.duplicateRows")}</TableHead>
                  <TableHead><span className="sr-only">{t("common.actions")}</span></TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {imports.map((item) => (
                  <TableRow key={item.id}>
                    <TableCell>{formatDate(item.createdAt)}</TableCell>
                    <TableCell>{formatSourceType(item.sourceType)}</TableCell>
                    <TableCell>
                      {item.filename || t("ledger.bankImport.apiSync")}
                      {(item.status === "importing" || item.status === "undoing") && (
                        <Badge variant="destructive" className="ml-2" title={t("ledger.importUndo.incompleteHint")}>
                          {t("ledger.importUndo.incomplete")}
                        </Badge>
                      )}
                    </TableCell>
                    <TableCell>{accountName(item.accountId)}</TableCell>
                    <TableCell>{item.importedRows}</TableCell>
                    <TableCell>{item.duplicateRows}</TableCell>
                    <TableCell className="text-right">
                      {/* the next bank sync would bring the transactions back */}
                      {item.sourceType !== "enablebanking" && (
                        <Button
                          type="button"
                          variant="ghost"
                          size="sm"
                          aria-label={t("ledger.importUndo.undoFile", { file: item.filename })}
                          onClick={() => {
                            setUndoing(item)
                            setConfirming(true)
                          }}
                        >
                          <Undo2 className="mr-2 h-4 w-4" />
                          {t("ledger.importUndo.button")}
                        </Button>
                      )}
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          </div>
        )}
        {undoing && (
          <LedgerImportUndoDialog
            batch={undoing}
            accountName={accountName(undoing.accountId)}
            open={confirming}
            onOpenChange={setConfirming}
          />
        )}
      </CardContent>
    </Card>
  )
}
