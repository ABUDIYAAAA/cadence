"use client";

import React, { useMemo, useState } from "react";
import { Check } from "lucide-react";
import type {
  CreateRoleRequest,
  GroupResponse,
  PermissionResponse,
  UpdateRoleRequest,
} from "@/types/fests";
import { apiErrorMessage } from "@/lib/utils";
import { Alert } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { Dialog } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";

/* -------------------------------------------------------------------------- */
/* Create / Edit Role Dialog                                                  */
/* -------------------------------------------------------------------------- */

function RoleFormDialogInner({
  mode,
  initialRole,
  permissions,
  onClose,
  onCreate,
  onUpdate,
  isPending,
}: {
  mode: "create" | "edit";
  initialRole: GroupResponse | null;
  permissions: PermissionResponse[];
  onClose: () => void;
  onCreate?: (payload: CreateRoleRequest) => Promise<unknown>;
  onUpdate?: (roleId: string, payload: UpdateRoleRequest) => Promise<unknown>;
  isPending: boolean;
}) {
  const [name, setName] = useState(initialRole?.name ?? "");
  const [isOrganiser, setIsOrganiser] = useState(
    initialRole?.is_organiser ?? false
  );
  const [selectedPerms, setSelectedPerms] = useState<string[]>(
    initialRole?.permissions ?? ["fest.read"]
  );
  const [error, setError] = useState<string | null>(null);

  const selectedSet = useMemo(() => new Set(selectedPerms), [selectedPerms]);

  const togglePerm = (key: string) => {
    setSelectedPerms((prev) =>
      prev.includes(key) ? prev.filter((k) => k !== key) : [...prev, key]
    );
  };

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    setError(null);

    const trimmedName = name.trim();
    if (trimmedName.length < 2 || trimmedName.length > 80) {
      setError("Role name must be between 2 and 80 characters.");
      return;
    }

    try {
      if (mode === "create" && onCreate) {
        await onCreate({
          name: trimmedName,
          is_organiser: isOrganiser,
          permissions: selectedPerms,
        });
      } else if (mode === "edit" && initialRole && onUpdate) {
        await onUpdate(initialRole.id, {
          name: trimmedName,
          is_organiser: isOrganiser,
          permissions: selectedPerms,
        });
      }
      onClose();
    } catch (err) {
      setError(
        apiErrorMessage(
          err,
          mode === "create" ? "Failed to create role." : "Failed to update role."
        )
      );
    }
  };

  return (
    <form
      id="fest-role-form"
      onSubmit={handleSubmit}
      className="space-y-4 font-sans text-xs"
    >
      {error && (
        <Alert
          variant="error"
          title={
            mode === "create"
              ? "Could not create role"
              : "Could not update role"
          }
        >
          {error}
        </Alert>
      )}

      <Input
        label="Role Name *"
        placeholder="e.g. Coordinator, Sponsorship Lead"
        value={name}
        onChange={(e) => {
          setName(e.target.value);
          if (error) setError(null);
        }}
        disabled={isPending}
        required
      />

      {/* Organiser flag */}
      <label className="flex items-start gap-2.5 rounded-[10px] border border-[var(--card-line)] bg-[var(--card-solid-subtle)] p-3 cursor-pointer">
        <input
          type="checkbox"
          checked={isOrganiser}
          onChange={(e) => setIsOrganiser(e.target.checked)}
          disabled={isPending}
          className="mt-0.5 h-3.5 w-3.5 rounded accent-[var(--color-blue)] cursor-pointer"
        />
        <div className="min-w-0">
          <p className="font-semibold text-[var(--ink-primary)]">
            Mark as organiser role
          </p>
          <p className="text-[11px] text-[var(--ink-secondary)] mt-0.5">
            Members in organiser roles are identified as part of the core fest
            organising team.
          </p>
        </div>
      </label>

      {/* Permission checklist */}
      <div className="space-y-2">
        <div className="flex items-center justify-between">
          <span className="text-xs font-semibold text-[var(--ink-primary)]">
            Permissions ({selectedPerms.length}/{permissions.length})
          </span>
          {permissions.length > 0 && (
            <div className="flex items-center gap-2 text-[11px]">
              <button
                type="button"
                disabled={isPending}
                onClick={() =>
                  setSelectedPerms(permissions.map((p) => p.key))
                }
                className="text-[var(--color-blue)] hover:underline cursor-pointer disabled:opacity-50"
              >
                Select all
              </button>
              <span className="text-[var(--ink-tertiary)]">·</span>
              <button
                type="button"
                disabled={isPending}
                onClick={() => setSelectedPerms([])}
                className="text-[var(--ink-secondary)] hover:text-[var(--ink-primary)] hover:underline cursor-pointer disabled:opacity-50"
              >
                Clear
              </button>
            </div>
          )}
        </div>

        <div className="space-y-1.5 max-h-60 overflow-y-auto pr-0.5">
          {permissions.map((perm) => {
            const checked = selectedSet.has(perm.key);
            return (
              <button
                key={perm.key}
                type="button"
                disabled={isPending}
                onClick={() => togglePerm(perm.key)}
                className={`w-full flex items-start gap-2.5 rounded-[10px] border p-2.5 text-left transition-colors cursor-pointer disabled:opacity-50 ${
                  checked
                    ? "border-[var(--color-blue)] bg-[var(--color-blue)]/8"
                    : "border-[var(--card-line)] bg-[var(--card-solid-subtle)] hover:border-[var(--ink-tertiary)]"
                }`}
              >
                <span
                  className={`mt-0.5 flex h-4 w-4 shrink-0 items-center justify-center rounded-[4px] border transition-colors ${
                    checked
                      ? "border-[var(--color-blue)] bg-[var(--color-blue)] text-white"
                      : "border-[var(--card-line)] bg-[var(--card-solid)]"
                  }`}
                >
                  {checked && <Check className="h-3 w-3" />}
                </span>
                <div className="min-w-0 flex-1">
                  <p className="font-mono text-[11px] font-semibold text-[var(--ink-primary)]">
                    {perm.key}
                  </p>
                  <p className="text-[11px] text-[var(--ink-secondary)] mt-0.5">
                    {perm.description}
                  </p>
                </div>
              </button>
            );
          })}
        </div>
      </div>
    </form>
  );
}

export function RoleFormDialog({
  open,
  mode,
  role,
  permissions,
  onClose,
  onCreate,
  onUpdate,
  isPending,
}: {
  open: boolean;
  mode: "create" | "edit";
  role: GroupResponse | null;
  permissions: PermissionResponse[];
  onClose: () => void;
  onCreate?: (payload: CreateRoleRequest) => Promise<unknown>;
  onUpdate?: (roleId: string, payload: UpdateRoleRequest) => Promise<unknown>;
  isPending: boolean;
}) {
  return (
    <Dialog
      open={open}
      onClose={() => {
        if (!isPending) onClose();
      }}
      title={mode === "create" ? "Create Role" : "Edit Role"}
      description={
        mode === "create"
          ? "Define a custom role and choose the exact permissions it grants."
          : `Update permissions and settings for "${role?.name ?? ""}".`
      }
      footer={
        <div className="flex justify-end gap-2">
          <Button
            variant="outline"
            size="sm"
            type="button"
            onClick={onClose}
            disabled={isPending}
          >
            Cancel
          </Button>
          <Button
            variant="primary"
            size="sm"
            type="submit"
            form="fest-role-form"
            isLoading={isPending}
          >
            {mode === "create" ? "Create Role" : "Save Changes"}
          </Button>
        </div>
      }
    >
      {open && (
        <RoleFormDialogInner
          key={role?.id ?? "new-role"}
          mode={mode}
          initialRole={role}
          permissions={permissions}
          onClose={onClose}
          onCreate={onCreate}
          onUpdate={onUpdate}
          isPending={isPending}
        />
      )}
    </Dialog>
  );
}

/* -------------------------------------------------------------------------- */
/* Delete Role Confirmation Dialog (type exact role name)                     */
/* -------------------------------------------------------------------------- */

export function DeleteRoleDialog({
  role,
  onClose,
  onConfirm,
  isPending,
}: {
  role: GroupResponse | null;
  onClose: () => void;
  onConfirm: (role: GroupResponse) => Promise<void>;
  isPending: boolean;
}) {
  const [confirmName, setConfirmName] = useState("");
  const [error, setError] = useState<string | null>(null);

  const handleClose = () => {
    if (isPending) return;
    setConfirmName("");
    setError(null);
    onClose();
  };

  const handleConfirm = async () => {
    if (!role || confirmName.trim() !== role.name) return;
    setError(null);
    try {
      await onConfirm(role);
      setConfirmName("");
      onClose();
    } catch (err) {
      setError(apiErrorMessage(err, "Failed to delete role."));
    }
  };

  return (
    <Dialog
      open={Boolean(role)}
      onClose={handleClose}
      title="Delete Role?"
      description={
        role
          ? `Permanently delete the "${role.name}" role from this fest.`
          : undefined
      }
      footer={
        <div className="flex justify-end gap-2">
          <Button
            variant="outline"
            size="sm"
            type="button"
            onClick={handleClose}
            disabled={isPending}
          >
            Cancel
          </Button>
          <Button
            variant="destructive"
            size="sm"
            type="button"
            disabled={!role || confirmName.trim() !== role.name}
            onClick={() => void handleConfirm()}
            isLoading={isPending}
          >
            Delete Role
          </Button>
        </div>
      }
    >
      <div className="space-y-3 font-sans text-xs">
        {error && (
          <Alert variant="error" title="Could not delete role">
            {error}
          </Alert>
        )}
        <p className="text-[var(--ink-secondary)]">
          Members currently assigned to this role will lose the permissions it
          grants. Type{" "}
          <span className="font-semibold text-[var(--ink-primary)] select-all">
            {role?.name}
          </span>{" "}
          to confirm.
        </p>
        <Input
          placeholder={role?.name ?? "Role name"}
          value={confirmName}
          onChange={(e) => setConfirmName(e.target.value)}
          disabled={isPending}
          autoComplete="off"
        />
      </div>
    </Dialog>
  );
}
