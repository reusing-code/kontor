import { useState } from "react"
import { useTranslation } from "react-i18next"
import { formatDate } from "@/lib/format"
import { useContracts } from "@/modules/contracts/hooks/use-contracts"
import { usePurchases } from "@/modules/purchases/hooks/use-purchases"
import { useAllCostEntries, useVehicles } from "@/modules/auto/hooks/use-vehicles"
import { REFERENCE_NAV_KEY, type ReferenceType } from "@/modules/ledger/lib/module-links"
import type { LedgerTransactionReference } from "@/modules/ledger/types"
import { Button } from "@/components/ui/button"
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select"

type TargetOption = { id: string; label: string }

function TargetSelect({ options, value, onChange, placeholder }: {
  options: TargetOption[]
  value: string
  onChange: (value: string) => void
  placeholder: string
}) {
  return (
    <Select value={value || undefined} onValueChange={onChange}>
      <SelectTrigger className="w-full" aria-label={placeholder}>
        <SelectValue placeholder={placeholder} />
      </SelectTrigger>
      <SelectContent>
        {options.map((option) => (
          <SelectItem key={option.id} value={option.id}>{option.label}</SelectItem>
        ))}
      </SelectContent>
    </Select>
  )
}

type TargetSelectProps = {
  value: string
  onChange: (value: string) => void
  placeholder: string
}

function PurchaseTargetSelect(props: TargetSelectProps) {
  const { data: purchases = [] } = usePurchases()
  return <TargetSelect options={purchases.map((purchase) => ({ id: purchase.id, label: purchase.itemName }))} {...props} />
}

function ContractTargetSelect(props: TargetSelectProps) {
  const { data: contracts = [] } = useContracts()
  return <TargetSelect options={contracts.map((contract) => ({ id: contract.id, label: contract.name }))} {...props} />
}

function VehicleTargetSelect(props: TargetSelectProps) {
  const { data: vehicles = [] } = useVehicles()
  return <TargetSelect options={vehicles.map((vehicle) => ({ id: vehicle.id, label: vehicle.name }))} {...props} />
}

// The cost entries of all vehicles, newest first, as "date · description or
// type · vehicle".
function CostTargetSelect(props: TargetSelectProps) {
  const { t } = useTranslation()
  const { data: costs = [] } = useAllCostEntries()
  const { data: vehicles = [] } = useVehicles()
  const vehicleNames = new Map(vehicles.map((vehicle) => [vehicle.id, vehicle.name]))
  const options = costs.map((cost) => ({
    id: cost.id,
    label: [formatDate(cost.date), cost.description || t(`costTypes.${cost.type}`), vehicleNames.get(cost.vehicleId)]
      .filter(Boolean)
      .join(" · "),
  }))
  return <TargetSelect options={options} {...props} />
}

export function LedgerTransactionReferencePicker({ availableTypes, onAdd }: {
  availableTypes: ReferenceType[]
  // Resolves to false when it failed; the chosen target stays selected then.
  onAdd: (reference: LedgerTransactionReference) => Promise<boolean>
}) {
  const { t } = useTranslation()
  const [referenceType, setReferenceType] = useState<ReferenceType>("purchase")
  const [referenceTargetId, setReferenceTargetId] = useState("")
  const [adding, setAdding] = useState(false)

  const effectiveReferenceType = availableTypes.includes(referenceType) ? referenceType : availableTypes[0]

  async function handleAddReference() {
    if (!effectiveReferenceType || !referenceTargetId) {
      return
    }
    setAdding(true)
    const added = await onAdd({ type: effectiveReferenceType, targetId: referenceTargetId })
    setAdding(false)
    if (added) setReferenceTargetId((current) => (current === referenceTargetId ? "" : current))
  }

  if (effectiveReferenceType === undefined) {
    return null
  }

  return (
    <div className="grid gap-2 md:grid-cols-[12rem_1fr_auto]">
      <Select
        value={effectiveReferenceType}
        onValueChange={(value) => { setReferenceType(value as ReferenceType); setReferenceTargetId("") }}
      >
        <SelectTrigger className="w-full" aria-label={t("ledger.referenceType")}>
          <SelectValue />
        </SelectTrigger>
        <SelectContent>
          {availableTypes.map((type) => (
            <SelectItem key={type} value={type}>{t(REFERENCE_NAV_KEY[type])}</SelectItem>
          ))}
        </SelectContent>
      </Select>
      {effectiveReferenceType === "purchase" && (
        <PurchaseTargetSelect value={referenceTargetId} onChange={setReferenceTargetId} placeholder={t("ledger.selectReferenceTarget")} />
      )}
      {effectiveReferenceType === "contract" && (
        <ContractTargetSelect value={referenceTargetId} onChange={setReferenceTargetId} placeholder={t("ledger.selectReferenceTarget")} />
      )}
      {effectiveReferenceType === "vehicle" && (
        <VehicleTargetSelect value={referenceTargetId} onChange={setReferenceTargetId} placeholder={t("ledger.selectReferenceTarget")} />
      )}
      {effectiveReferenceType === "cost" && (
        <CostTargetSelect value={referenceTargetId} onChange={setReferenceTargetId} placeholder={t("ledger.selectReferenceTarget")} />
      )}
      <Button type="button" variant="outline" onClick={() => void handleAddReference()} disabled={adding}>{t("ledger.addReference")}</Button>
    </div>
  )
}
