import { useMemo } from "react"
import { formatDate } from "@/lib/format"
import { useTranslation } from "react-i18next"
import { useLedgerCategories } from "@/modules/ledger/hooks/use-ledger-categories"
import { useLedgerEmailOrders } from "@/modules/ledger/hooks/use-ledger-email"
import { LedgerSplitEditor } from "@/modules/ledger/components/ledger-split-editor"
import { emailOrderTitle } from "@/modules/ledger/lib/ledger-utils"
import type { LedgerTransaction } from "@/modules/ledger/types"
import { LedgerTransferManager } from "@/modules/ledger/components/ledger-transfer-manager"
import { LedgerTransactionFieldsCard } from "@/modules/ledger/components/ledger-transaction-fields-card"
import { LedgerTransactionNoteForm } from "@/modules/ledger/components/ledger-transaction-note-form"
import { LedgerTransactionReferences } from "@/modules/ledger/components/ledger-transaction-references"
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card"

export function LedgerTransactionDetailsCard({ transaction }: { transaction: LedgerTransaction }) {
  const { t } = useTranslation()
  const { data: ledgerCategories = [] } = useLedgerCategories()
  const { data: emailOrders = [] } = useLedgerEmailOrders()

  const linkedEmailOrders = useMemo(
    () => emailOrders.filter((order) => (transaction.emailOrderIds ?? []).includes(order.id)),
    [emailOrders, transaction.emailOrderIds],
  )

  return (
    <div className="space-y-6">
      <LedgerTransactionFieldsCard transaction={transaction} categories={ledgerCategories} />

      <Card>
        <CardHeader>
          <CardTitle>{t("ledger.split.title")}</CardTitle>
        </CardHeader>
        <CardContent>
          <LedgerSplitEditor key={transaction.id} transaction={transaction} categories={ledgerCategories} />
        </CardContent>
      </Card>

      <Card>
        <CardHeader>
          <CardTitle>{t("ledger.internalTransfer")}</CardTitle>
        </CardHeader>
        <CardContent className="space-y-4">
          <LedgerTransferManager transaction={transaction} />
        </CardContent>
      </Card>

      <Card>
        <CardHeader>
          <CardTitle>{t("ledger.additionalInformation")}</CardTitle>
        </CardHeader>
        <CardContent className="space-y-4">
          <div className="space-y-2">
            <div className="text-sm font-medium">{t("ledger.email.orders")}</div>
            {linkedEmailOrders.length === 0 ? (
              <p className="text-sm text-muted-foreground">{t("ledger.email.noLinkedOrders")}</p>
            ) : (
              linkedEmailOrders.map((order) => (
                <div key={order.id} className="rounded-md border p-3 text-sm">
                  <div className="font-medium">{emailOrderTitle(order)}</div>
                  <div className="text-xs text-muted-foreground">{formatDate(order.orderDate)}</div>
                  <div className="mt-2 space-y-1 text-muted-foreground">
                    {(order.items ?? []).map((item, index) => (
                      <div key={`${order.id}-${index}`}>{item.quantity}x {item.name}</div>
                    ))}
                  </div>
                </div>
              ))
            )}
          </div>

          <LedgerTransactionNoteForm transaction={transaction} />
          <LedgerTransactionReferences transaction={transaction} orders={linkedEmailOrders} />
        </CardContent>
      </Card>
    </div>
  )
}
