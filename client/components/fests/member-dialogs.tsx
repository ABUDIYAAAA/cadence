"use client";

import React, { useMemo, useRef, useState } from "react";
import {
  AlertCircle,
  Check,
  CheckCircle2,
  Download,
  Upload,
} from "lucide-react";
import type {
  AddMemberRequest,
  BulkAddMemberItem,
  BulkAddMembersRequest,
  BulkAddMembersResponse,
  GroupResponse,
  MemberResponse,
} from "@/types/fests";
import { apiErrorMessage } from "@/lib/utils";
import { Alert } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Dialog } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";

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
  label = "Assign role groups",
}: {
  groups: GroupResponse[];
  selectedIds: string[];
  onToggle: (id: string) => void;
  disabled?: boolean;
  label?: string;
}) {
  return (
    <div className="space-y-1.5">
      <span className="block text-xs font-semibold text-[var(--ink-primary)]">
        {label}
      </span>
      {groups.length === 0 ? (
        <p className="text-[11px] text-[var(--ink-tertiary)]">
          No assignable groups available.
        </p>
      ) : (
        <div className="flex flex-wrap gap-1.5">
          {groups.map((group) => {
            const selected = selectedIds.includes(group.id);
            return (
              <button
                key={group.id}
                type="button"
                disabled={disabled}
                onClick={() => onToggle(group.id)}
                className={`inline-flex items-center gap-1.5 rounded-full border px-2.5 py-1 text-[11px] font-medium capitalize transition-colors cursor-pointer disabled:opacity-50 ${
                  selected
                    ? "border-[var(--color-blue)] bg-[var(--color-blue)]/10 text-[var(--color-blue)]"
                    : "border-[var(--card-line)] bg-[var(--card-solid-subtle)] text-[var(--ink-secondary)] hover:text-[var(--ink-primary)]"
                }`}
              >
                {selected && <Check className="h-3 w-3" />}
                <span>{group.name}</span>
              </button>
            );
          })}
        </div>
      )}
    </div>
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
    setSelectedIds((prev) => {
      const current = prev ?? activeIds;
      return current.includes(id)
        ? current.filter((x) => x !== id)
        : [...current, id];
    });
  };

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    setError(null);

    const trimmedEmail = email.trim().toLowerCase();
    if (!trimmedEmail || !trimmedEmail.includes("@")) {
      setError("Please enter a valid email address.");
      return;
    }

    try {
      await onSubmit({
        email: trimmedEmail,
        name: name.trim() || undefined,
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
          label="Name (optional)"
          placeholder="Display name for pending invite"
          value={name}
          onChange={(e) => setName(e.target.value)}
          disabled={isPending}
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
/* Bulk Add Members Dialog (CSV paste / upload)                               */
/* -------------------------------------------------------------------------- */

function parseCsvLine(line: string): string[] {
  const cells: string[] = [];
  let current = "";
  let inQuotes = false;

  for (let i = 0; i < line.length; i++) {
    const ch = line[i];
    if (inQuotes) {
      if (ch === '"') {
        if (line[i + 1] === '"') {
          current += '"';
          i++;
        } else {
          inQuotes = false;
        }
      } else {
        current += ch;
      }
    } else if (ch === '"') {
      inQuotes = true;
    } else if (ch === ",") {
      cells.push(current.trim());
      current = "";
    } else {
      current += ch;
    }
  }
  cells.push(current.trim());
  return cells;
}

function parseBulkCsv(
  raw: string,
  assignableGroups: GroupResponse[],
  defaultGroupIds: string[]
): { items: BulkAddMemberItem[]; error: string | null } {
  const lines = raw
    .split(/\r?\n/)
    .map((l) => l.trim())
    .filter(Boolean);

  if (lines.length === 0) {
    return { items: [], error: null };
  }

  const groupByName = new Map(
    assignableGroups.map((g) => [g.name.toLowerCase(), g.id])
  );

  const firstCells = parseCsvLine(lines[0]).map((c) => c.toLowerCase());
  const hasHeader =
    firstCells.includes("email") ||
    firstCells.includes("e-mail") ||
    firstCells.includes("mail");

  const emailIdx = hasHeader
    ? firstCells.findIndex((c) => c === "email" || c === "e-mail" || c === "mail")
    : 0;
  const nameIdx = hasHeader
    ? firstCells.findIndex((c) => c === "name" || c === "full_name" || c === "full name")
    : 1;
  const roleIdx = hasHeader
    ? firstCells.findIndex(
        (c) => c === "role" || c === "roles" || c === "group" || c === "groups"
      )
    : 2;

  if (emailIdx === -1) {
    return { items: [], error: 'CSV header must include an "email" column.' };
  }

  const dataLines = hasHeader ? lines.slice(1) : lines;
  const items: BulkAddMemberItem[] = [];

  for (const line of dataLines) {
    const cells = parseCsvLine(line);
    const email = (cells[emailIdx] ?? "").trim();
    if (!email) continue;

    const name = nameIdx >= 0 ? (cells[nameIdx] ?? "").trim() : "";
    const rawRoles = roleIdx >= 0 ? (cells[roleIdx] ?? "").trim() : "";

    let roleIds: string[] = defaultGroupIds;
    if (rawRoles) {
      const matched = rawRoles
        .split(/[;|]/)
        .map((r) => groupByName.get(r.trim().toLowerCase()))
        .filter((id): id is string => Boolean(id));
      if (matched.length > 0) {
        roleIds = Array.from(new Set(matched));
      }
    }

    items.push({
      email,
      name: name || undefined,
      role_ids: roleIds.length > 0 ? roleIds : undefined,
    });
  }

  return { items, error: null };
}

export function BulkAddMembersDialog({
  open,
  onClose,
  groups,
  onSubmit,
  isPending,
}: {
  open: boolean;
  onClose: () => void;
  groups: GroupResponse[];
  onSubmit: (payload: BulkAddMembersRequest) => Promise<BulkAddMembersResponse>;
  isPending: boolean;
}) {
  const assignableGroups = useMemo(
    () => groups.filter((g) => !isOwnerGroup(g)),
    [groups]
  );

  const fileInputRef = useRef<HTMLInputElement>(null);
  const [csvText, setCsvText] = useState("");
  const [defaultIds, setDefaultIds] = useState<string[] | null>(null);
  const [submitError, setSubmitError] = useState<string | null>(null);
  const [result, setResult] = useState<BulkAddMembersResponse | null>(null);

  const activeDefaultIds = useMemo(
    () => defaultIds ?? getDefaultGroupIds(assignableGroups),
    [defaultIds, assignableGroups]
  );

  const parsed = useMemo(
    () => parseBulkCsv(csvText, assignableGroups, activeDefaultIds),
    [csvText, assignableGroups, activeDefaultIds]
  );

  const reset = () => {
    setCsvText("");
    setDefaultIds(null);
    setSubmitError(null);
    setResult(null);
  };

  const handleClose = () => {
    if (isPending) return;
    reset();
    onClose();
  };

  const toggleDefaultGroup = (id: string) => {
    setDefaultIds((prev) => {
      const current = prev ?? activeDefaultIds;
      return current.includes(id)
        ? current.filter((x) => x !== id)
        : [...current, id];
    });
  };

  const handleFileUpload = (e: React.ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0];
    e.target.value = "";
    if (!file) return;
    const reader = new FileReader();
    reader.onload = () => {
      if (typeof reader.result === "string") {
        setCsvText(reader.result);
        setResult(null);
        setSubmitError(null);
      }
    };
    reader.readAsText(file);
  };

  const handleDownloadSample = () => {
    const sampleRole =
      assignableGroups.find((g) => g.is_organiser)?.name ??
      assignableGroups[0]?.name ??
      "organiser";
    const sample = [
      "email,name,role",
      `alice@college.edu,Alice Smith,${sampleRole}`,
      "bob@college.edu,Bob Jones,",
    ].join("\n");
    const blob = new Blob([sample], { type: "text/csv;charset=utf-8;" });
    const url = URL.createObjectURL(blob);
    const a = document.createElement("a");
    a.href = url;
    a.download = "fest-members-sample.csv";
    a.click();
    URL.revokeObjectURL(url);
  };

  const handleSubmit = async () => {
    if (parsed.items.length === 0) return;
    setSubmitError(null);
    try {
      const res = await onSubmit({ members: parsed.items });
      setResult(res);
    } catch (err) {
      setSubmitError(apiErrorMessage(err, "Bulk add failed."));
    }
  };

  return (
    <Dialog
      open={open}
      onClose={handleClose}
      title="Bulk Add Members"
      description="Upload or paste CSV rows (email, optional name, optional role). Rows without a role use the default group below."
      className="max-w-xl"
      footer={
        result ? (
          <div className="flex justify-end gap-2">
            <Button variant="primary" size="sm" onClick={handleClose}>
              Done
            </Button>
          </div>
        ) : (
          <div className="flex w-full items-center justify-between gap-2">
            <span className="text-[11px] text-[var(--ink-secondary)] tabular-nums">
              {parsed.items.length}{" "}
              {parsed.items.length === 1 ? "row" : "rows"} ready
            </span>
            <div className="flex items-center gap-2">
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
                onClick={() => void handleSubmit()}
                disabled={parsed.items.length === 0 || Boolean(parsed.error)}
                isLoading={isPending}
              >
                Import Members
              </Button>
            </div>
          </div>
        )
      }
    >
      {result ? (
        <div className="space-y-3 font-sans text-xs">
          <div className="grid grid-cols-3 gap-2">
            <div className="rounded-[10px] border border-[var(--card-line)] bg-[var(--card-solid-subtle)] p-3">
              <p className="text-[11px] text-[var(--ink-secondary)]">Added</p>
              <p className="text-lg font-bold text-[var(--color-emerald)] tabular-nums">
                {result.added.length}
              </p>
            </div>
            <div className="rounded-[10px] border border-[var(--card-line)] bg-[var(--card-solid-subtle)] p-3">
              <p className="text-[11px] text-[var(--ink-secondary)]">Skipped</p>
              <p className="text-lg font-bold text-[var(--color-amber)] tabular-nums">
                {result.skipped.length}
              </p>
            </div>
            <div className="rounded-[10px] border border-[var(--card-line)] bg-[var(--card-solid-subtle)] p-3">
              <p className="text-[11px] text-[var(--ink-secondary)]">Errors</p>
              <p className="text-lg font-bold text-[var(--color-coral)] tabular-nums">
                {result.errors.length}
              </p>
            </div>
          </div>

          {result.added.length > 0 && (
            <div className="flex items-center gap-1.5 text-[var(--color-emerald)]">
              <CheckCircle2 className="h-3.5 w-3.5 shrink-0" />
              <span>
                Successfully added {result.added.length}{" "}
                {result.added.length === 1 ? "member" : "members"}.
              </span>
            </div>
          )}

          {result.skipped.length > 0 && (
            <div className="space-y-1">
              <p className="font-semibold text-[var(--ink-primary)]">
                Skipped (already members):
              </p>
              <div className="flex flex-wrap gap-1 max-h-24 overflow-y-auto">
                {result.skipped.map((em) => (
                  <Badge key={em} variant="subtle" size="sm">
                    {em}
                  </Badge>
                ))}
              </div>
            </div>
          )}

          {result.errors.length > 0 && (
            <div className="space-y-1">
              <p className="font-semibold text-[var(--color-coral)] flex items-center gap-1">
                <AlertCircle className="h-3.5 w-3.5" />
                <span>Failed rows:</span>
              </p>
              <ul className="space-y-1 max-h-32 overflow-y-auto rounded-[10px] border border-[var(--card-line)] bg-[var(--card-solid-subtle)] p-2">
                {result.errors.map((errItem) => (
                  <li
                    key={`${errItem.index}-${errItem.email}`}
                    className="text-[11px] text-[var(--ink-secondary)]"
                  >
                    <span className="font-mono text-[var(--ink-primary)]">
                      Row {errItem.index + 1} ({errItem.email || "empty"})
                    </span>
                    : {errItem.reason}
                  </li>
                ))}
              </ul>
            </div>
          )}
        </div>
      ) : (
        <div className="space-y-3.5 font-sans text-xs">
          {(submitError || parsed.error) && (
            <Alert variant="error" title="Import error">
              {submitError || parsed.error}
            </Alert>
          )}

          <div className="flex flex-wrap items-center gap-2">
            <input
              ref={fileInputRef}
              type="file"
              accept=".csv,text/csv"
              onChange={handleFileUpload}
              className="hidden"
            />
            <Button
              type="button"
              variant="outline"
              size="sm"
              disabled={isPending}
              onClick={() => fileInputRef.current?.click()}
              className="h-8 text-xs gap-1.5"
            >
              <Upload className="h-3.5 w-3.5" />
              <span>Upload CSV</span>
            </Button>
            <Button
              type="button"
              variant="ghost"
              size="sm"
              onClick={handleDownloadSample}
              className="h-8 text-xs gap-1.5 text-[var(--ink-secondary)]"
            >
              <Download className="h-3.5 w-3.5" />
              <span>Download sample</span>
            </Button>
          </div>

          <Textarea
            label="CSV Content"
            rows={5}
            placeholder={"email,name,role\nalice@college.edu,Alice Smith,organiser\nbob@college.edu,Bob Jones,"}
            value={csvText}
            onChange={(e) => {
              setCsvText(e.target.value);
              if (submitError) setSubmitError(null);
            }}
            disabled={isPending}
            className="font-mono text-[11px]"
          />

          <RoleGroupPicker
            label="Default role group (fallback when CSV role is blank)"
            groups={assignableGroups}
            selectedIds={activeDefaultIds}
            onToggle={toggleDefaultGroup}
            disabled={isPending}
          />
        </div>
      )}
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
    setSelectedIds((prev) => {
      const current = prev ?? activeIds;
      return current.includes(id)
        ? current.filter((x) => x !== id)
        : [...current, id];
    });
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
