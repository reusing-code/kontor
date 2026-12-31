import { useState } from "react"
import { createRoute, Link } from "@tanstack/react-router"
import { useTranslation } from "react-i18next"
import { usePageTitle } from "@/hooks/use-page-title"
import { pageError } from "@/lib/query-error"
import { QueryError } from "@/components/query-error"
import { toast } from "sonner"
import { ChartColumn, Plus, Upload } from "lucide-react"
import { rootRoute } from "@/routes/__root"
import { moduleGuard } from "@/modules/guard"
import {
  useVehicle,
  useVehicleSummary,
  useCostEntries,
  useCreateCostEntry,
  useUpdateCostEntry,
  useDeleteCostEntry,
  useImportCostEntries,
  useUpdateVehicle,
} from "@/modules/auto/hooks/use-vehicles"
import type { CostEntry, CostEntryFormData, VehicleFormData } from "@/modules/auto/types"
import { Button } from "@/components/ui/button"
import { CostEntriesTable } from "@/modules/auto/components/cost-entries-table"
import { CostEntryDialog } from "@/modules/auto/components/cost-entry-dialog"
import { VehicleDashboard } from "@/modules/auto/components/vehicle-dashboard"
import { VehicleDialog } from "@/modules/auto/components/vehicle-dialog"
import { DeleteConfirmDialog } from "@/components/delete-confirm-dialog"
import { ItemImportDialog } from "@/components/item-import-dialog"
import costImportSpec from "../../../../../cost-import-spec.txt?raw"
import { LinkedTransactionsList } from "@/components/linked-transactions-list"
import { PaperlessDocumentsSection } from "@/components/paperless/paperless-documents-section"
import { EmailSourceSection } from "@/components/email-source-section"
import { usePaperlessConfig } from "@/hooks/use-paperless"
import { Separator } from "@/components/ui/separator"
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card"
import { Dialog, DialogContent, DialogHeader, DialogTitle } from "@/components/ui/dialog"

export const autoVehicleDetailRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/auto/vehicles/$vehicleId",
  beforeLoad: moduleGuard("auto"),
  component: AutoVehicleDetailPage,
})

function AutoVehicleDetailPage() {
  const { t } = useTranslation()
  const { vehicleId } = autoVehicleDetailRoute.useParams()
  const vehicleQuery = useVehicle(vehicleId)
  const { data: vehicle } = vehicleQuery
  const { data: summary } = useVehicleSummary(vehicleId)
  const costsQuery = useCostEntries(vehicleId)
  const { data: costEntries = [] } = costsQuery
  const createCostEntry = useCreateCostEntry(vehicleId)
  const updateCostEntry = useUpdateCostEntry(vehicleId)
  const deleteCostEntry = useDeleteCostEntry(vehicleId)
  const importCostEntries = useImportCostEntries(vehicleId)
  const updateVehicle = useUpdateVehicle()

  usePageTitle(vehicle?.name ?? t("nav.auto"), t("app.title"))

  const [costDialogOpen, setCostDialogOpen] = useState(false)
  const [importOpen, setImportOpen] = useState(false)
  const [editingEntry, setEditingEntry] = useState<CostEntry | null>(null)
  const [deletingEntry, setDeletingEntry] = useState<CostEntry | null>(null)
  const [editingVehicle, setEditingVehicle] = useState(false)
  const [documentsEntry, setDocumentsEntry] = useState<CostEntry | null>(null)
  const { data: paperlessConfig } = usePaperlessConfig()
  const paperlessConfigured = paperlessConfig?.configured ?? false

  function handleCreateCost(data: CostEntryFormData) {
    return createCostEntry.mutateAsync(data, { onSuccess: () => toast.success(t("costEntry.created")) })
  }

  function handleUpdateCost(data: CostEntryFormData) {
    if (!editingEntry) return Promise.resolve()
    return updateCostEntry.mutateAsync(
      { id: editingEntry.id, data },
      { onSuccess: () => toast.success(t("costEntry.updated")) },
    )
  }

  function handleDeleteCost() {
    if (!deletingEntry) return
    deleteCostEntry.mutate(deletingEntry.id, {
      onSuccess: () => toast.success(t("costEntry.deleted")),
    })
    setDeletingEntry(null)
  }

  function handleUpdateVehicle(data: VehicleFormData) {
    if (!vehicle) return Promise.resolve()
    return updateVehicle.mutateAsync(
      { id: vehicle.id, data },
      { onSuccess: () => toast.success(t("vehicle.updated")) },
    )
  }

  const error = pageError(vehicleQuery) ?? pageError(costsQuery)
  if (error) {
    return <QueryError error={error} onRetry={() => void Promise.all([vehicleQuery.refetch(), costsQuery.refetch()])} />
  }

  return (
    <div className="space-y-6">
      <div className="flex items-center gap-4">
        <h1 className="text-2xl font-bold">{vehicle?.name ?? "..."}</h1>
        <div className="ml-auto flex gap-2">
          <Button variant="outline" asChild>
            <Link to="/auto/vehicles/$vehicleId/statistics" params={{ vehicleId }}>
              <ChartColumn className="mr-2 h-4 w-4" />
              {t("vehicleSummary.statistics")}
            </Link>
          </Button>
          <Button variant="outline" onClick={() => setEditingVehicle(true)}>
            {t("vehicle.editVehicle")}
          </Button>
          <Button variant="outline" onClick={() => setImportOpen(true)}>
            <Upload className="mr-2 h-4 w-4" />
            {t("import.button")}
          </Button>
          <Button onClick={() => setCostDialogOpen(true)}>
            <Plus className="mr-2 h-4 w-4" />
            {t("costEntry.create")}
          </Button>
        </div>
      </div>

      {summary && <VehicleDashboard summary={summary} />}

      <PaperlessDocumentsSection
        entityType="vehicle"
        entityId={vehicleId}
        entityUrl={`${window.location.origin}/auto/vehicles/${vehicleId}`}
      />

      <Card>
        <CardHeader>
          <CardTitle>{t("ledger.linkedTransactions")}</CardTitle>
        </CardHeader>
        <CardContent>
          <LinkedTransactionsList transactionIds={vehicle?.linkedTransactionIds ?? []} />
        </CardContent>
      </Card>

      <Separator />

      <h2 className="text-xl font-semibold">{t("costEntry.entries")}</h2>

      <CostEntriesTable
        entries={costEntries}
        onEdit={(e) => setEditingEntry(e)}
        onDelete={(e) => setDeletingEntry(e)}
        onDocuments={paperlessConfigured ? (e) => setDocumentsEntry(e) : undefined}
      />

      <Dialog open={!!documentsEntry} onOpenChange={(open) => { if (!open) setDocumentsEntry(null) }}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>{t("paperless.documents")}</DialogTitle>
          </DialogHeader>
          {documentsEntry && (
            <PaperlessDocumentsSection
              entityType="cost"
              entityId={documentsEntry.id}
              entityUrl={`${window.location.origin}/auto/vehicles/${vehicleId}`}
              variant="inline"
            />
          )}
          {documentsEntry && <EmailSourceSection entityType="cost" entityId={documentsEntry.id} variant="inline" />}
        </DialogContent>
      </Dialog>

      <CostEntryDialog
        open={costDialogOpen}
        onOpenChange={setCostDialogOpen}
        onSubmit={handleCreateCost}
      />

      <CostEntryDialog
        open={!!editingEntry}
        onOpenChange={(open) => { if (!open) setEditingEntry(null) }}
        costEntry={editingEntry}
        onSubmit={handleUpdateCost}
      />

      <ItemImportDialog
        open={importOpen}
        onOpenChange={setImportOpen}
        title={t("import.titles.costs")}
        specText={costImportSpec}
        importMutation={importCostEntries}
      />

      <VehicleDialog
        open={editingVehicle}
        onOpenChange={setEditingVehicle}
        vehicle={vehicle}
        onSubmit={handleUpdateVehicle}
      />

      <DeleteConfirmDialog
        open={!!deletingEntry}
        onOpenChange={(open) => { if (!open) setDeletingEntry(null) }}
        description={t("costEntry.deleteConfirm", { name: deletingEntry?.description ?? deletingEntry?.type ?? "" })}
        onConfirm={handleDeleteCost}
      />
    </div>
  )
}
