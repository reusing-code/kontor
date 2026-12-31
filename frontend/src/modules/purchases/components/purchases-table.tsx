import { Fragment, useState } from "react"
import { formatDate, formatMoney } from "@/lib/format"
import { Link } from "@tanstack/react-router"
import { useTranslation } from "react-i18next"
import { ChevronRight, ExternalLink, FileText, BookOpen, MoreVertical } from "lucide-react"
import type { Purchase } from "@/modules/purchases/types"
import { purchaseFields } from "@/modules/purchases/config/purchase-fields"
import { purchaseSortValues } from "@/modules/purchases/config/purchase-sort"
import { SortableTableHead, type TableSorting } from "@/components/sortable-table-head"
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table"
import { Button } from "@/components/ui/button"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
import { PaperlessLinksIndicator } from "@/components/paperless/paperless-links-indicator"
import { usePaperlessLinkIndex } from "@/hooks/use-paperless"
import { sortRows } from "@/lib/table-sort"
import { cn } from "@/lib/utils"

const tableColumns = purchaseFields
  .filter((f) => f.showInTable)
  .sort((a, b) => a.tableOrder - b.tableOrder)

const detailFields = purchaseFields.filter((f) => !f.showInTable)

interface PurchasesTableProps {
  purchases: Purchase[]
  onEdit: (purchase: Purchase) => void
  onDelete: (purchase: Purchase) => void
  // Makes the headers sortable; without it the rows keep the given order.
  sorting?: TableSorting
  // Shown instead of the rows when there are none.
  emptyText?: string
}

function formatCellValue(purchase: Purchase, key: string): string {
  const value = purchase[key as keyof Purchase]
  if (value === undefined || value === null || value === "") return "-"
  if (key === "price") return formatMoney(Number(value))
  if (key === "purchaseDate") return formatDate(value as string)
  return String(value)
}

interface PurchaseDetailRowProps {
  purchase: Purchase
  colSpan: number
}

function PurchaseDetailRow({ purchase, colSpan }: PurchaseDetailRowProps) {
  const { t } = useTranslation()

  return (
    <TableRow className="bg-muted/30 hover:bg-muted/30">
      <TableCell colSpan={colSpan} className="p-0">
        <div className="grid grid-cols-2 md:grid-cols-3 lg:grid-cols-4 gap-4 p-4">
            {detailFields.map((field) => {
              const value = formatCellValue(purchase, field.key)
              if (value === "-" && field.type === "textarea") return null
              return (
                <div key={field.key} className={cn(field.type === "textarea" ? "col-span-full" : "")}>
                  <div className="text-xs text-muted-foreground">{t(field.i18nKey)}</div>
                  <div className={cn("text-sm", field.type === "textarea" && "whitespace-pre-wrap")}>
                    {field.type === "url" && value !== "-" ? (
                      <a
                        href={value}
                        target="_blank"
                        rel="noopener noreferrer"
                        className="text-primary hover:underline break-all"
                      >
                        {value}
                      </a>
                    ) : (
                      value
                    )}
                  </div>
                </div>
              )
            })}
          </div>
      </TableCell>
    </TableRow>
  )
}

export function PurchasesTable({ purchases, onEdit, onDelete, sorting, emptyText }: PurchasesTableProps) {
  const { t } = useTranslation()
  const [expandedId, setExpandedId] = useState<string | null>(null)
  const paperlessLinks = usePaperlessLinkIndex("purchase")
  const sort = sorting?.sort
  const rows = sort ? sortRows(purchases, purchaseSortValues[sort.key], sort.direction) : purchases

  const totalColumns = tableColumns.length + 3 // +1 chevron, +1 links, +1 actions

  const toggleExpand = (id: string) => {
    setExpandedId((prev) => (prev === id ? null : id))
  }

  return (
    <div className="rounded-md border">
      <Table>
        <TableHeader>
          <TableRow>
            <TableHead className="w-10" />
            {tableColumns.map((col) => (
              <SortableTableHead key={col.key} sortKey={col.key} sorting={sorting}>{t(col.i18nKey)}</SortableTableHead>
            ))}
            <TableHead>{t("purchase.links")}</TableHead>
            <TableHead className="w-12" />
          </TableRow>
        </TableHeader>
        <TableBody>
          {rows.length === 0 ? (
            <TableRow>
              <TableCell colSpan={totalColumns} className="text-center text-muted-foreground py-8">
                {emptyText ?? t("purchase.noPurchases")}
              </TableCell>
            </TableRow>
          ) : (
            rows.map((purchase) => {
              const isExpanded = expandedId === purchase.id
              return (
                <Fragment key={purchase.id}>
                    <TableRow
                      className="cursor-pointer select-none"
                      onClick={() => toggleExpand(purchase.id)}
                      onKeyDown={(e) => {
                        if (e.key === "Enter" || e.key === " ") {
                          e.preventDefault()
                          toggleExpand(purchase.id)
                        }
                      }}
                      tabIndex={0}
                    >
                      <TableCell className="w-10">
                        <ChevronRight
                          className={cn(
                            "h-4 w-4 transition-transform duration-200",
                            isExpanded && "rotate-90"
                          )}
                        />
                      </TableCell>
                       {tableColumns.map((col) => (
                         <TableCell key={col.key}>
                           {col.key === "itemName" ? (
                             <Link to="/purchases/$purchaseId" params={{ purchaseId: purchase.id }} className="text-primary hover:underline" onClick={(e) => e.stopPropagation()}>
                               {formatCellValue(purchase, col.key)}
                             </Link>
                           ) : (
                             formatCellValue(purchase, col.key)
                           )}
                         </TableCell>
                       ))}
                      <TableCell onClick={(e) => e.stopPropagation()}>
                        <div className="flex items-center gap-1">
                          <PaperlessLinksIndicator links={paperlessLinks?.get(purchase.id)} to={`/purchases/${purchase.id}`} />
                          {purchase.descriptionUrl && (
                            <Button variant="ghost" size="icon" className="h-8 w-8" asChild>
                              <a href={purchase.descriptionUrl} target="_blank" rel="noopener noreferrer" aria-label={t("purchase.openDescription", { name: purchase.itemName })} title={t("purchaseFields.descriptionUrl")}>
                                <ExternalLink className="h-4 w-4" />
                              </a>
                            </Button>
                          )}
                          {purchase.invoiceUrl && (
                            <Button variant="ghost" size="icon" className="h-8 w-8" asChild>
                              <a href={purchase.invoiceUrl} target="_blank" rel="noopener noreferrer" aria-label={t("purchase.openInvoice", { name: purchase.itemName })} title={t("purchaseFields.invoiceUrl")}>
                                <FileText className="h-4 w-4" />
                              </a>
                            </Button>
                          )}
                          {purchase.handbookUrl && (
                            <Button variant="ghost" size="icon" className="h-8 w-8" asChild>
                              <a href={purchase.handbookUrl} target="_blank" rel="noopener noreferrer" aria-label={t("purchase.openHandbook", { name: purchase.itemName })} title={t("purchaseFields.handbookUrl")}>
                                <BookOpen className="h-4 w-4" />
                              </a>
                            </Button>
                          )}
                        </div>
                      </TableCell>
                      <TableCell onClick={(e) => e.stopPropagation()}>
                        <DropdownMenu>
                          <DropdownMenuTrigger asChild>
                            <Button variant="ghost" size="icon" className="h-8 w-8" aria-label={t("common.actionsFor", { name: purchase.itemName })} title={t("common.actions")}>
                              <MoreVertical className="h-4 w-4" />
                            </Button>
                          </DropdownMenuTrigger>
                          <DropdownMenuContent align="end">
                            <DropdownMenuItem onClick={() => onEdit(purchase)}>
                              {t("common.edit")}
                            </DropdownMenuItem>
                            <DropdownMenuItem onClick={() => onDelete(purchase)} className="text-destructive">
                              {t("common.delete")}
                            </DropdownMenuItem>
                          </DropdownMenuContent>
                        </DropdownMenu>
                      </TableCell>
                    </TableRow>
                    {isExpanded && <PurchaseDetailRow purchase={purchase} colSpan={totalColumns} />}
                </Fragment>
              )
            })
          )}
        </TableBody>
      </Table>
    </div>
  )
}
