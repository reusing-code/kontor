import { useId, useState } from "react"
import { useTranslation } from "react-i18next"
import { toast } from "sonner"
import { useDeleteModuleData } from "@/hooks/use-settings"
import type { ModuleId } from "@/types/modules"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import { DeleteConfirmDialog } from "@/components/delete-confirm-dialog"

interface ModuleWipeDialogProps {
  id: ModuleId
  label: string
  open: boolean
  onOpenChange: (open: boolean) => void
  onExport: () => void
  exporting: boolean
}

// Nothing brings the data back but an export, so the dialog offers one and
// asks for the module name.
export function ModuleWipeDialog({ id, label, open, onOpenChange, onExport, exporting }: ModuleWipeDialogProps) {
  const { t } = useTranslation()
  const [typed, setTyped] = useState("")
  const inputId = useId()
  const deleteData = useDeleteModuleData(id)

  function handleOpenChange(next: boolean) {
    setTyped("")
    onOpenChange(next)
  }

  async function handleDelete() {
    await deleteData.mutateAsync()
    toast.success(t("settings.moduleWiped", { module: label }))
  }

  return (
    <DeleteConfirmDialog
      open={open}
      onOpenChange={handleOpenChange}
      description={t("settings.moduleWipeConfirm", { module: label })}
      actionLabel={t("settings.moduleWipeButton")}
      confirmDisabled={typed.trim() !== label}
      onConfirm={handleDelete}
    >
      <div className="space-y-4">
        <div className="flex items-center justify-between gap-3 rounded-md border p-3">
          <p className="text-sm">{t("settings.moduleWipeExportFirst")}</p>
          <Button variant="outline" size="sm" onClick={onExport} disabled={exporting || deleteData.isPending}>
            {t("settings.moduleExportButton")}
          </Button>
        </div>
        <div className="space-y-2">
          <Label htmlFor={inputId}>{t("settings.moduleWipeType", { module: label })}</Label>
          <Input
            id={inputId}
            value={typed}
            onChange={(e) => setTyped(e.target.value)}
            disabled={deleteData.isPending}
            autoComplete="off"
          />
        </div>
      </div>
    </DeleteConfirmDialog>
  )
}
