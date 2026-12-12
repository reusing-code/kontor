import { useState } from "react"
import { useTranslation } from "react-i18next"
import { useCategories } from "@/hooks/use-categories"
import { useDialogSubmit } from "@/hooks/use-dialog-submit"
import type { CategoryKind } from "@/types/category"
import { Button } from "@/components/ui/button"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import { Label } from "@/components/ui/label"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"

interface MoveItemDialogProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  kind: CategoryKind
  itemName: string
  currentCategoryId: string
  // Moves the item; the dialog closes once the promise resolves.
  onMove: (categoryId: string) => Promise<unknown>
}

// MoveItemDialog picks another category of the module for a contract or
// purchase. It starts at the current category; mount it only while open so
// every opening starts there again.
export function MoveItemDialog({ open, onOpenChange, kind, itemName, currentCategoryId, onMove }: MoveItemDialogProps) {
  const { t } = useTranslation()
  const { data: categories = [] } = useCategories(kind)
  const [categoryId, setCategoryId] = useState(currentCategoryId)
  const [pending, setPending] = useState(false)
  const submit = useDialogSubmit(onMove, onOpenChange)

  async function handleMove() {
    setPending(true)
    try {
      await submit(categoryId)
    } finally {
      setPending(false)
    }
  }

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-md">
        <DialogHeader>
          <DialogTitle>{t("category.moveTitle")}</DialogTitle>
          <DialogDescription>{t("category.moveDescription", { name: itemName })}</DialogDescription>
        </DialogHeader>
        <div className="space-y-2">
          <Label htmlFor="move-item-category">{t("category.moveTarget")}</Label>
          <Select value={categoryId} onValueChange={setCategoryId}>
            <SelectTrigger id="move-item-category" className="w-full">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              {categories.map((category) => (
                <SelectItem key={category.id} value={category.id}>
                  {category.nameKey ? t(category.nameKey) : category.name}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        </div>
        <DialogFooter>
          <Button type="button" variant="outline" onClick={() => onOpenChange(false)}>
            {t("common.cancel")}
          </Button>
          <Button type="button" disabled={pending || categoryId === currentCategoryId} onClick={handleMove}>
            {t("category.moveAction")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
