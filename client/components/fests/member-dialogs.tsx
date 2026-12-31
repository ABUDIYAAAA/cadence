"use client";

import React, { useMemo, useState } from "react";
import type {
  AddMemberRequest,
  GroupResponse,
  MemberResponse,
} from "@/types/fests";
import { apiErrorMessage } from "@/lib/utils";
import { Alert } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { Dialog } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Select } from "@/components/ui/select";

function isOwnerGroup(g: GroupResponse): boolean {
  return g.is_system && g.name === "owner";
}

function getDefaultGroupIds(assignableGroups: GroupResponse[]): string[] {
  if (assignableGroups.length === 0) return [];
  const organiser = assignableGroups.find((g) => g.is_organiser);
  return organiser ? [organiser.id] : [assignableGroups[0].id];
}

function RoleGroupPicker({
  groups,
  selectedIds,
  onToggle,
  disabled,
  label = "Role",
}: {
  groups: GroupResponse[];
  selectedIds: string[];
  onToggle: (id: string) => void;
  disabled?: boolean;
  label?: string;
}) {
  const options = useMemo(
    () =>
      groups.map((group) => ({
        value: group.id,
        label: group.name.charAt(0).toUpperCase() + group.name.slice(1),
      })),
    [groups]
  );

  const selectedValue = selectedIds[0] ?? "";

  if (groups.length === 0) {
    return (
      <div className="space-y-1.5">
        <span className="block text-xs font-semibold text-[var(--ink-primary)]">
          {label}
        </span>
        <p className="text-[11px] text-[var(--ink-tertiary)]">
          No assignable roles available.
        </p>
      </div>
    );
  }

  return (
    <Select
      label={label}
      value={selectedValue}
      onChange={(e) => {
        if (e.target.value) {
          onToggle(e.target.value);
        }
      }}
      options={options}
      placeholder="Select a role"
      disabled={disabled}
      className="h-9 text-xs"
    />
  );
}

/* -------------------------------------------------------------------------- */
/* Add Single Member Dialog                                                   */
/* -------------------------------------------------------------------------- */

export function AddMemberDialog({
  open,
  onClose,
  groups,
  onSubmit,
  isPending,
}: {
  open: boolean;
  onClose: () => void;
  groups: GroupResponse[];
  onSubmit: (payload: AddMemberRequest) => Promise<unknown>;
  isPending: boolean;
}) {
  const assignableGroups = useMemo(
    () => groups.filter((g) => !isOwnerGroup(g)),
    [groups]
  );

  const [email, setEmail] = useState("");
  const [name, setName] = useState("");
  const [selectedIds, setSelectedIds] = useState<string[] | null>(null);
  const [error, setError] = useState<string | null>(null);

  const activeIds = useMemo(
    () => selectedIds ?? getDefaultGroupIds(assignableGroups),
    [selectedIds, assignableGroups]
  );

  const reset = () => {
    setEmail("");
    setName("");
    setSelectedIds(null);
    setError(null);
  };

  const handleClose = () => {
    if (isPending) return;
    reset();
    onClose();
  };

  const toggleGroup = (id: string) => {
    setSelectedIds([id]);
  };

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    setError(null);

    const trimmedEmail = email.trim().toLowerCase();
    if (!trimmedEmail || !trimmedEmail.includes("@")) {
      setError("Please enter a valid email address.");
      return;
    }

    const trimmedName = name.trim();
    if (!trimmedName) {
      setError("Please enter a display name.");
      return;
    }

    try {
      await onSubmit({
        email: trimmedEmail,
        name: trimmedName,
        role_ids: activeIds.length > 0 ? activeIds : undefined,
      });
      reset();
      onClose();
    } catch (err) {
      setError(apiErrorMessage(err, "Failed to add member."));
    }
  };

  return (
    <Dialog
      open={open}
      onClose={handleClose}
      title="Add Member"
      description="Invite a teammate by email. If they haven't signed in yet, they'll be added as a pending invite."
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
            variant="primary"
            size="sm"
            type="submit"
            form="add-fest-member-form"
            isLoading={isPending}
          >
            Add Member
          </Button>
        </div>
      }
    >
      <form
        id="add-fest-member-form"
        onSubmit={handleSubmit}
        className="space-y-3.5 font-sans text-xs"
      >
        {error && (
          <Alert variant="error" title="Could not add member">
            {error}
          </Alert>
        )}

        <Input
          label="Email *"
          type="email"
          placeholder="member@college.edu"
          value={email}
          onChange={(e) => {
            setEmail(e.target.value);
            if (error) setError(null);
          }}
          disabled={isPending}
          required
        />

        <Input
          label="Name *"
          placeholder="Display name"
          value={name}
          onChange={(e) => {
            setName(e.target.value);
            if (error) setError(null);
          }}
          disabled={isPending}
          required
        />

        <RoleGroupPicker
          groups={assignableGroups}
          selectedIds={activeIds}
          onToggle={toggleGroup}
          disabled={isPending}
        />
      </form>
    </Dialog>
  );
}

/* -------------------------------------------------------------------------- */
/* Edit Member Roles Dialog                                                   */
/* -------------------------------------------------------------------------- */

export function EditMemberRolesDialog({
  member,
  groups,
  onClose,
  onSubmit,
  isPending,
}: {
  member: MemberResponse | null;
  groups: GroupResponse[];
  onClose: () => void;
  onSubmit: (memberId: string, roleIds: string[]) => Promise<unknown>;
  isPending: boolean;
}) {
  const assignableGroups = useMemo(
    () => groups.filter((g) => !isOwnerGroup(g)),
    [groups]
  );

  const [selectedIds, setSelectedIds] = useState<string[] | null>(null);
  const [error, setError] = useState<string | null>(null);

  const activeIds = useMemo(() => {
    if (selectedIds !== null) return selectedIds;
    if (!member) return [];
    return member.groups.filter((g) => !isOwnerGroup(g)).map((g) => g.id);
  }, [selectedIds, member]);

  const handleClose = () => {
    if (isPending) return;
    setSelectedIds(null);
    setError(null);
    onClose();
  };

  const toggleGroup = (id: string) => {
    setError(null);
    setSelectedIds([id]);
  };

  const handleSave = async () => {
    if (!member) return;
    if (activeIds.length === 0) {
      setError("Select at least one role group.");
      return;
    }
    setError(null);
    try {
      await onSubmit(member.id, activeIds);
      setSelectedIds(null);
      onClose();
    } catch (err) {
      setError(apiErrorMessage(err, "Failed to update member roles."));
    }
  };

  return (
    <Dialog
      open={Boolean(member)}
      onClose={handleClose}
      title="Edit Member Roles"
      description={
        member
          ? `Update role groups for ${member.name || member.email}.`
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
            variant="primary"
            size="sm"
            type="button"
            onClick={() => void handleSave()}
            disabled={activeIds.length === 0}
            isLoading={isPending}
          >
            Save Roles
          </Button>
        </div>
      }
    >
      <div className="space-y-3.5 font-sans text-xs">
        {error && (
          <Alert variant="error" title="Could not update roles">
            {error}
          </Alert>
        )}
        <RoleGroupPicker
          groups={assignableGroups}
          selectedIds={activeIds}
          onToggle={toggleGroup}
          disabled={isPending}
        />
      </div>
    </Dialog>
  );
}

/* -------------------------------------------------------------------------- */
/* Remove Member Confirmation Dialog                                          */
/* -------------------------------------------------------------------------- */

export function RemoveMemberDialog({
  member,
  onClose,
  onConfirm,
  isPending,
}: {
  member: MemberResponse | null;
  onClose: () => void;
  onConfirm: (member: MemberResponse) => Promise<void>;
  isPending: boolean;
}) {
  return (
    <Dialog
      open={Boolean(member)}
      onClose={() => {
        if (!isPending) onClose();
      }}
      title="Remove Member?"
      description={
        member
          ? `Remove ${member.name || member.email} from this fest.`
          : undefined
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
            variant="destructive"
            size="sm"
            type="button"
            onClick={() => member && void onConfirm(member)}
            isLoading={isPending}
          >
            Remove Member
          </Button>
        </div>
      }
    >
      <p className="text-xs text-[var(--ink-secondary)]">
        They will immediately lose access to this fest workspace. You can
        re-invite them later if needed.
      </p>
    </Dialog>
  );
}

/* -------------------------------------------------------------------------- */
/* Transfer Ownership Confirmation Dialog (Owner only)                        */
/* -------------------------------------------------------------------------- */

export function TransferOwnershipDialog({
  member,
  festName,
  onClose,
  onConfirm,
  isPending,
}: {
  member: MemberResponse | null;
  festName: string;
  onClose: () => void;
  onConfirm: (member: MemberResponse) => Promise<void>;
  isPending: boolean;
}) {
  const [confirmText, setConfirmText] = useState("");
  const [error, setError] = useState<string | null>(null);

  const handleClose = () => {
    if (isPending) return;
    setConfirmText("");
    setError(null);
    onClose();
  };

  const handleConfirm = async () => {
    if (!member || confirmText.trim() !== festName) return;
    setError(null);
    try {
      await onConfirm(member);
      setConfirmText("");
      onClose();
    } catch (err) {
      setError(apiErrorMessage(err, "Failed to transfer ownership."));
    }
  };

  return (
    <Dialog
      open={Boolean(member)}
      onClose={handleClose}
      title="Transfer Fest Ownership?"
      description={
        member
          ? `Transfer ownership of "${festName}" to ${member.name || member.email}.`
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
            disabled={!member || confirmText.trim() !== festName}
            onClick={() => void handleConfirm()}
            isLoading={isPending}
          >
            Transfer Ownership
          </Button>
        </div>
      }
    >
      <div className="space-y-3 font-sans text-xs">
        {error && (
          <Alert variant="error" title="Transfer failed">
            {error}
          </Alert>
        )}
        <p className="text-[var(--ink-secondary)]">
          You will no longer be the owner of this fest and will be moved to the
          organiser role. Type{" "}
          <span className="font-semibold text-[var(--ink-primary)] select-all">
            {festName}
          </span>{" "}
          to confirm.
        </p>
        <Input
          placeholder={festName}
          value={confirmText}
          onChange={(e) => setConfirmText(e.target.value)}
          disabled={isPending}
          autoComplete="off"
        />
      </div>
    </Dialog>
  );
}
