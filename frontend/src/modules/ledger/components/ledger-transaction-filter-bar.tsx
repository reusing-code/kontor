import { useId, useState, type ReactNode } from "react"
import { useTranslation } from "react-i18next"
import { X } from "lucide-react"
import { DebouncedInput } from "@/components/debounced-input"
import { LedgerCategorySelect } from "@/modules/ledger/components/ledger-category-select"
import { formatLedgerReviewStatus } from "@/modules/ledger/lib/ledger-utils"
import { formatAmountInput, parseAmountInput } from "@/modules/ledger/lib/splits"
import { ledgerTransactionDirections, ledgerTransactionSorts, type LedgerTransactionFilter } from "@/modules/ledger/lib/transaction-filter"
import type { LedgerCategory } from "@/modules/ledger/types"
import { Button } from "@/components/ui/button"
import { Label } from "@/components/ui/label"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"

const anyValue = "any"
const uncategorizedValue = "uncategorized"

interface LedgerTransactionFilterBarProps {
  filter: LedgerTransactionFilter
  categories: LedgerCategory[]
  // only the changed fields; undefined removes a filter
  onChange: (change: LedgerTransactionFilter) => void
  // offered while there is something to clear
  onClear?: () => void
}

function Field({ label, children }: { label: string; children: (id: string) => ReactNode }) {
  const id = useId()
  return (
    <div className="min-w-0 space-y-1">
      <Label htmlFor={id} className="text-xs text-muted-foreground">{label}</Label>
      {children(id)}
    </div>
  )
}

interface ChoiceProps<T extends string> {
  label: string
  value: T | undefined
  // the choice for undefined; without it the options hold the default
  anyLabel?: string
  options: { value: T; label: string }[]
  onChange: (value: T | undefined) => void
}

function Choice<T extends string>({ label, value, anyLabel, options, onChange }: ChoiceProps<T>) {
  return (
    <Field label={label}>
      {(id) => (
        <Select value={value ?? anyValue} onValueChange={(next) => onChange(options.find((option) => option.value === next)?.value)}>
          <SelectTrigger id={id} className="w-40"><SelectValue /></SelectTrigger>
          <SelectContent>
            {anyLabel !== undefined && <SelectItem value={anyValue}>{anyLabel}</SelectItem>}
            {options.map((option) => <SelectItem key={option.value} value={option.value}>{option.label}</SelectItem>)}
          </SelectContent>
        </Select>
      )}
    </Field>
  )
}

const asTyped = (text: string) => text

// LedgerTransactionFilterBar edits the filters and the order of a transaction
// list. Typed fields apply after a pause, the others right away.
export function LedgerTransactionFilterBar({ filter, categories, onChange, onClear }: LedgerTransactionFilterBarProps) {
  const { t, i18n } = useTranslation()
  // a new key drops text that was typed but not applied yet
  const [clearCount, setClearCount] = useState(0)

  const dateField = (name: "dateFrom" | "dateTo") => (
    <Field label={t(`ledger.transactionFilter.${name}`)}>
      {(id) => (
        <DebouncedInput
          id={id}
          type="date"
          className="w-40"
          value={filter[name]}
          format={asTyped}
          parse={(text) => text || undefined}
          onCommit={(value) => onChange({ [name]: value })}
        />
      )}
    </Field>
  )
  const amountField = (name: "minAmount" | "maxAmount") => (
    <Field label={t(`ledger.transactionFilter.${name}`)}>
      {(id) => (
        <DebouncedInput
          id={id}
          inputMode="decimal"
          autoComplete="off"
          className="w-28"
          title={t("ledger.transactionFilter.amountHint", { example: formatAmountInput(1250, i18n.language) })}
          value={filter[name]}
          format={(minor) => formatAmountInput(minor, i18n.language)}
          parse={(text) => (text.trim() === "" ? undefined : parseAmountInput(text) ?? null)}
          onCommit={(value) => onChange({ [name]: value })}
        />
      )}
    </Field>
  )

  return (
    <fieldset key={clearCount} aria-label={t("ledger.transactionFilter.label")} className="contents">
      <Field label={t("ledger.transactionFilter.q")}>
        {(id) => (
          <DebouncedInput
            id={id}
            type="search"
            className="w-60"
            placeholder={t("ledger.transactionFilter.qPlaceholder")}
            value={filter.q}
            format={asTyped}
            parse={(text) => text.trim() || undefined}
            onCommit={(q) => onChange({ q })}
          />
        )}
      </Field>
      <Field label={t("ledger.category")}>
        {(id) => (
          <LedgerCategorySelect
            id={id}
            className="w-52"
            categories={categories}
            noneLabel={t("ledger.transactionFilter.anyCategory")}
            extraOption={{ value: uncategorizedValue, label: t("ledger.transactionFilter.uncategorized") }}
            value={filter.uncategorized ? uncategorizedValue : filter.categoryId ?? ""}
            onValueChange={(value) =>
              onChange(
                value === uncategorizedValue
                  ? { categoryId: undefined, uncategorized: true }
                  : { categoryId: value || undefined, uncategorized: undefined },
              )
            }
          />
        )}
      </Field>
      <Choice
        label={t("ledger.reviewState")}
        value={filter.reviewStatus}
        anyLabel={t("ledger.transactionFilter.anyReviewStatus")}
        options={(["needsReview", "confirmed"] as const).map((value) => ({ value, label: formatLedgerReviewStatus(value) }))}
        onChange={(reviewStatus) => onChange({ reviewStatus })}
      />
      {dateField("dateFrom")}
      {dateField("dateTo")}
      {amountField("minAmount")}
      {amountField("maxAmount")}
      <Choice
        label={t("ledger.transactionFilter.direction")}
        value={filter.direction}
        anyLabel={t("ledger.transactionFilter.directions.any")}
        options={ledgerTransactionDirections.map((value) => ({ value, label: t(`ledger.transactionFilter.directions.${value}`) }))}
        onChange={(direction) => onChange({ direction })}
      />
      <Choice
        label={t("ledger.transactionFilter.sort")}
        value={filter.sort ?? "date"}
        options={ledgerTransactionSorts.map((value) => ({ value, label: t(`ledger.transactionFilter.sorts.${value}`) }))}
        onChange={(sort) => onChange({ sort })}
      />
      {onClear && (
        <Button
          type="button"
          variant="ghost"
          onClick={() => {
            setClearCount((count) => count + 1)
            onClear()
          }}
        >
          <X className="mr-2 h-4 w-4" />
          {t("ledger.transactionFilter.clear")}
        </Button>
      )}
    </fieldset>
  )
}
