"use client";

import React, { useMemo, useState } from "react";
import {
  AlertTriangle,
  CheckCircle2,
  Plus,
  Trash2,
  Upload,
  Users,
  XCircle,
} from "lucide-react";
import {
  useAddEventUser,
  useEventUsers,
  useImportEventUsers,
  useRemoveEventUser,
} from "@/hooks/events/use-event-management";
import {
  autoMatchColumn,
  EMAIL_REGEX,
  parseCsvTable,
} from "@/lib/csv-parser";
import { useToast } from "@/providers/toast-provider";
import { apiErrorMessage } from "@/lib/utils";
import type {
  ImportEventUsersResponse,
  MissingFestMember,
} from "@/types/events";
import { Alert } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  CsvColumnMapper,
  type CsvColumnField,
} from "@/components/ui/csv-column-mapper";
import { Dialog } from "@/components/ui/dialog";
import { EmptyState } from "@/components/ui/empty-state";
import { Input } from "@/components/ui/input";
import { Skeleton } from "@/components/ui/skeleton";

const USER_CSV_FIELDS: CsvColumnField[] = [
  { key: "email", label: "Email", required: true },
  { key: "name", label: "Display Name" },
];

type PendingConfirmAction =
  | { kind: "single"; email: string; name: string }
  | { kind: "import"; users: Array<{ email: string; name?: string }> };

export function EventUsersTab({
  festSlug,
  eventSlug,
  visibility,
  canManage,
}: {
  festSlug: string;
  eventSlug: string;
  visibility: string;
  canManage: boolean;
}) {
  const toast = useToast();
  const {
    data: users = [],
    isLoading,
    isError,
    error,
    refetch,
  } = useEventUsers(festSlug, eventSlug);

  const addUser = useAddEventUser(festSlug, eventSlug);
  const importUsers = useImportEventUsers(festSlug, eventSlug);
  const removeUser = useRemoveEventUser(festSlug, eventSlug);

  // Single add state
  const [email, setEmail] = useState("");
  const [name, setName] = useState("");
  const [singleError, setSingleError] = useState<string | null>(null);
  const [removingId, setRemovingId] = useState<string | null>(null);

  // CSV import state
  const [showCsv, setShowCsv] = useState(false);
  const [csvText, setCsvText] = useState("");
  const [fileName, setFileName] = useState<string | null>(null);
  const [mapping, setMapping] = useState<Record<string, string>>({
    email: "",
    name: "",
  });
  const [importError, setImportError] = useState<string | null>(null);
  const [importResult, setImportResult] =
    useState<ImportEventUsersResponse | null>(null);

  // Backfill confirmation dialog state
  const [confirmState, setConfirmState] = useState<{
    warning: string;
    missing: MissingFestMember[];
    action: PendingConfirmAction;
  } | null>(null);

  const table = useMemo(() => parseCsvTable(csvText), [csvText]);

  const parsedCsvUsers = useMemo(() => {
    if (table.rows.length === 0 || !mapping.email) return [];
    const eIdx = Number(mapping.email);
    const nIdx = mapping.name ? Number(mapping.name) : -1;
    const seen = new Set<string>();
    return table.rows.map((cells, i) => {
      const em = (cells[eIdx] ?? "").trim().toLowerCase();
      const nm = nIdx >= 0 ? (cells[nIdx] ?? "").trim() : "";
      let reason = "";
      if (!em) reason = "Missing email";
      else if (!EMAIL_REGEX.test(em)) reason = "Invalid email format";
      else if (seen.has(em)) reason = "Duplicate in CSV";
      else seen.add(em);
      return {
        rowNumber: i + 1,
        email: em,
        name: nm,
        valid: !reason,
        reason,
      };
    });
  }, [table.rows, mapping]);

  const validCsvUsers = useMemo(
    () => parsedCsvUsers.filter((r) => r.valid),
    [parsedCsvUsers]
  );

  const handleSourceChange = (text: string, uploadedName?: string) => {
    setCsvText(text);
    setFileName(uploadedName ?? null);
    setImportResult(null);
    setImportError(null);
    const parsed = parseCsvTable(text);
    setMapping({
      email: autoMatchColumn(parsed.headers, [
        "email",
        "e-mail",
        "mail",
        "email address",
      ]),
      name: autoMatchColumn(parsed.headers, [
        "name",
        "full name",
        "full_name",
        "display name",
        "member",
      ]),
    });
  };

  const handleSingleAdd = async (e: React.FormEvent) => {
    e.preventDefault();
    setSingleError(null);
    const trimmedEmail = email.trim().toLowerCase();
    if (!EMAIL_REGEX.test(trimmedEmail)) {
      setSingleError("Please enter a valid email address.");
      return;
    }
    const trimmedName = name.trim();
    try {
      const res = await addUser.mutateAsync({
        email: trimmedEmail,
        name: trimmedName || undefined,
      });
      if (res.requires_confirmation && res.missing_fest_members?.length) {
        setConfirmState({
          warning:
            res.warning ||
            "This user is not yet in the fest and will be added as a participant.",
          missing: res.missing_fest_members,
          action: { kind: "single", email: trimmedEmail, name: trimmedName },
        });
        return;
      }
      setEmail("");
      setName("");
      toast.success(`Added ${trimmedEmail} to event users.`);
    } catch (err) {
      setSingleError(apiErrorMessage(err, "Failed to add user."));
    }
  };

  const handleImportSubmit = async () => {
    if (validCsvUsers.length === 0) return;
    setImportError(null);
    setImportResult(null);
    const payloadUsers = validCsvUsers.map((u) => ({
      email: u.email,
      name: u.name || undefined,
    }));
    try {
      const res = await importUsers.mutateAsync({ users: payloadUsers });
      if (res.requires_confirmation && res.missing_fest_members?.length) {
        setConfirmState({
          warning:
            res.warning ||
            `${res.missing_fest_members.length} users are not yet in the fest and will be added.`,
          missing: res.missing_fest_members,
          action: { kind: "import", users: payloadUsers },
        });
        return;
      }
      setImportResult(res);
      toast.success(`Added ${res.added_count} event users.`);
    } catch (err) {
      setImportError(apiErrorMessage(err, "Failed to import users."));
    }
  };

  const handleConfirmBackfill = async () => {
    if (!confirmState) return;
    const { action } = confirmState;
    try {
      if (action.kind === "single") {
        await addUser.mutateAsync({
          email: action.email,
          name: action.name || undefined,
          confirm_add_to_fest: true,
        });
        setEmail("");
        setName("");
        toast.success(
          `Added ${action.email} to the fest and this event.`,
          "User added"
        );
      } else {
        const res = await importUsers.mutateAsync({
          users: action.users,
          confirm_add_to_fest: true,
        });
        setImportResult(res);
        toast.success(
          `Added ${res.added_count} users (${res.fest_added_count} backfilled into fest).`,
          "Import complete"
        );
      }
      setConfirmState(null);
    } catch (err) {
      const msg = apiErrorMessage(err, "Failed to confirm import.");
      if (action.kind === "single") setSingleError(msg);
      else setImportError(msg);
      setConfirmState(null);
    }
  };

  const handleRemove = async (id: string, label: string) => {
    setRemovingId(id);
    try {
      await removeUser.mutateAsync(id);
      toast.info(`Removed ${label} from event users.`);
    } catch (err) {
      toast.error(apiErrorMessage(err, "Failed to remove user."), "Error");
    } finally {
      setRemovingId(null);
    }
  };

  const isConfirmPending = addUser.isPending || importUsers.isPending;

  return (
    <div className="space-y-5 font-sans">
      {visibility !== "restricted" && (
        <Alert variant="warning" title="Event is currently public">
          Users listed here are tracked for this event. Set Visibility to{" "}
          <strong>Restricted</strong> in Details if you want only these users to
          see it (even after publishing).
        </Alert>
      )}

      {canManage && (
        <section className="rounded-[16px] border border-[var(--card-line)] bg-[var(--card-solid)] p-5 space-y-4">
          <div className="flex flex-wrap items-center justify-between gap-3">
            <div>
              <h2 className="text-sm font-semibold text-[var(--ink-primary)]">
                Add event users
              </h2>
              <p className="text-xs text-[var(--ink-secondary)] mt-0.5">
                Add individually or import a CSV. Anyone not yet in the fest
                triggers a confirmation warning before being added.
              </p>
            </div>
            <Button
              type="button"
              variant={showCsv ? "outline" : "secondary"}
              size="sm"
              onClick={() => {
                setShowCsv((prev) => !prev);
                setImportError(null);
                setImportResult(null);
              }}
              className="h-8 px-3 text-xs gap-1.5"
            >
              <Upload className="h-3.5 w-3.5" />
              <span>{showCsv ? "Hide CSV import" : "Import CSV"}</span>
            </Button>
          </div>

          {!showCsv ? (
            <form onSubmit={handleSingleAdd} className="space-y-3">
              {singleError && (
                <Alert variant="error" title="Could not add user">
                  {singleError}
                </Alert>
              )}
              <div className="grid grid-cols-1 sm:grid-cols-[1fr_1fr_auto] gap-2.5 items-end">
                <Input
                  label="Email *"
                  type="email"
                  placeholder="student@college.edu"
                  value={email}
                  onChange={(e) => {
                    setEmail(e.target.value);
                    if (singleError) setSingleError(null);
                  }}
                  disabled={addUser.isPending}
                  required
                />
                <Input
                  label="Display name (optional)"
                  placeholder="Full name"
                  value={name}
                  onChange={(e) => setName(e.target.value)}
                  disabled={addUser.isPending}
                />
                <Button
                  type="submit"
                  variant="primary"
                  size="sm"
                  isLoading={addUser.isPending}
                  className="h-9 px-4 text-xs gap-1.5"
                >
                  <Plus className="h-3.5 w-3.5" />
                  <span>Add user</span>
                </Button>
              </div>
            </form>
          ) : (
            <div className="space-y-4">
              {importError && (
                <Alert variant="error" title="Import failed">
                  {importError}
                </Alert>
              )}

              <CsvColumnMapper
                csvText={csvText}
                fileName={fileName}
                table={table}
                fields={USER_CSV_FIELDS}
                mapping={mapping}
                onSourceChange={handleSourceChange}
                onMappingChange={(key, col) =>
                  setMapping((prev) => ({ ...prev, [key]: col }))
                }
                disabled={importUsers.isPending}
                placeholder={
                  "Email,Name\nalice@college.edu,Alice Smith\nbob@college.edu,Bob Jones"
                }
              />

              {parsedCsvUsers.length > 0 && (
                <div className="overflow-x-auto max-h-60 overflow-y-auto rounded-[12px] border border-[var(--card-line)]">
                  <table className="w-full text-left text-xs border-collapse">
                    <thead className="sticky top-0 bg-[var(--card-solid-subtle)] border-b border-[var(--card-line)] text-[var(--ink-secondary)]">
                      <tr>
                        <th className="px-3 py-2 font-semibold w-10">#</th>
                        <th className="px-3 py-2 font-semibold">Email</th>
                        <th className="px-3 py-2 font-semibold">Name</th>
                        <th className="px-3 py-2 font-semibold">Status</th>
                      </tr>
                    </thead>
                    <tbody className="divide-y divide-[var(--card-line)]">
                      {parsedCsvUsers.map((row) => (
                        <tr
                          key={row.rowNumber}
                          className={
                            row.valid ? "" : "bg-[var(--color-coral-dim)]/30"
                          }
                        >
                          <td className="px-3 py-2 font-mono text-[var(--ink-tertiary)] tabular-nums">
                            {row.rowNumber}
                          </td>
                          <td className="px-3 py-2 text-[var(--ink-primary)]">
                            {row.email || "—"}
                          </td>
                          <td className="px-3 py-2 text-[var(--ink-secondary)]">
                            {row.name || "—"}
                          </td>
                          <td className="px-3 py-2">
                            {row.valid ? (
                              <span className="inline-flex items-center gap-1 text-[var(--color-emerald)] font-medium">
                                <CheckCircle2 className="h-3.5 w-3.5" />
                                <span>Ready</span>
                              </span>
                            ) : (
                              <span className="inline-flex items-center gap-1 text-[var(--color-coral)] font-medium">
                                <XCircle className="h-3.5 w-3.5" />
                                <span>{row.reason}</span>
                              </span>
                            )}
                          </td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              )}

              {importResult && (
                <Alert variant="info" title="Import summary">
                  Added {importResult.added_count} users (
                  {importResult.fest_added_count} backfilled into fest), skipped{" "}
                  {importResult.skipped_count}, errors{" "}
                  {importResult.error_count}.
                </Alert>
              )}

              <div className="flex items-center justify-end gap-2">
                <Button
                  type="button"
                  variant="primary"
                  size="sm"
                  disabled={validCsvUsers.length === 0 || !mapping.email}
                  isLoading={importUsers.isPending}
                  onClick={() => void handleImportSubmit()}
                  className="h-9 px-4 text-xs"
                >
                  Check &amp; import{" "}
                  {validCsvUsers.length > 0 ? `${validCsvUsers.length} ` : ""}
                  {validCsvUsers.length === 1 ? "user" : "users"}
                </Button>
              </div>
            </div>
          )}
        </section>
      )}

      {isError && (
        <Alert variant="error" title="Could not load event users">
          <div className="flex flex-col sm:flex-row sm:items-center justify-between gap-2">
            <span>{apiErrorMessage(error, "Failed to load event users.")}</span>
            <Button
              variant="outline"
              size="sm"
              onClick={() => refetch()}
              className="h-8 px-3 text-xs shrink-0"
            >
              Try again
            </Button>
          </div>
        </Alert>
      )}

      <section className="rounded-[16px] border border-[var(--card-line)] bg-[var(--card-solid)] p-5 space-y-4">
        <h2 className="text-sm font-semibold text-[var(--ink-primary)] flex items-center gap-2">
          <Users className="h-4 w-4 text-[var(--ink-secondary)]" />
          <span>Event users ({users.length})</span>
        </h2>

        {isLoading ? (
          <div className="space-y-2.5">
            {Array.from({ length: 3 }).map((_, i) => (
              <Skeleton key={i} className="h-12 w-full rounded-[10px]" />
            ))}
          </div>
        ) : users.length === 0 ? (
          <EmptyState
            title="No event users added"
            description="Add users individually or import a CSV to grant access or track attendees for this event."
          />
        ) : (
          <div className="divide-y divide-[var(--card-line)] rounded-[12px] border border-[var(--card-line)]">
            {users.map((u) => (
              <div
                key={u.id}
                className="flex items-center justify-between gap-3 px-4 py-3"
              >
                <div className="min-w-0 flex-1">
                  <div className="flex flex-wrap items-center gap-2">
                    <span className="text-sm font-medium text-[var(--ink-primary)] truncate">
                      {u.name || u.email}
                    </span>
                    {u.pending && (
                      <Badge variant="amber" size="sm">
                        Pending login
                      </Badge>
                    )}
                    <Badge variant={u.in_fest ? "emerald" : "subtle"} size="sm">
                      {u.in_fest ? "In fest" : "Not in fest"}
                    </Badge>
                  </div>
                  {u.name && (
                    <p className="text-xs text-[var(--ink-secondary)] truncate">
                      {u.email}
                    </p>
                  )}
                </div>

                {canManage && (
                  <Button
                    type="button"
                    variant="ghost"
                    size="icon"
                    aria-label={`Remove ${u.email}`}
                    disabled={removingId === u.id}
                    isLoading={removingId === u.id}
                    onClick={() => void handleRemove(u.id, u.email)}
                    className="h-8 w-8 text-[var(--ink-tertiary)] hover:text-[var(--color-coral)] hover:bg-[var(--color-coral-dim)] shrink-0"
                  >
                    <Trash2 className="h-3.5 w-3.5" />
                  </Button>
                )}
              </div>
            ))}
          </div>
        )}
      </section>

      {/* Backfill Confirmation Modal */}
      <Dialog
        open={Boolean(confirmState)}
        onClose={() => {
          if (!isConfirmPending) setConfirmState(null);
        }}
        title="Add missing users to fest?"
        description="Some users are not yet members of this fest."
        footer={
          <div className="flex justify-end gap-2">
            <Button
              type="button"
              variant="outline"
              size="sm"
              onClick={() => setConfirmState(null)}
              disabled={isConfirmPending}
            >
              Cancel
            </Button>
            <Button
              type="button"
              variant="primary"
              size="sm"
              isLoading={isConfirmPending}
              onClick={() => void handleConfirmBackfill()}
            >
              Yes, add to fest &amp; continue
            </Button>
          </div>
        }
      >
        <div className="space-y-3 font-sans text-xs">
          <div className="flex items-start gap-2 rounded-[10px] border border-[var(--color-amber-border)] bg-[var(--color-amber-dim)]/50 p-3 text-[var(--ink-primary)]">
            <AlertTriangle className="h-4 w-4 shrink-0 text-[var(--color-amber)] mt-0.5" />
            <p>{confirmState?.warning}</p>
          </div>

          <div className="max-h-48 overflow-y-auto rounded-[10px] border border-[var(--card-line)] divide-y divide-[var(--card-line)]">
            {confirmState?.missing.map((m) => (
              <div
                key={m.email}
                className="flex items-center justify-between gap-2 px-3 py-2"
              >
                <span className="font-medium text-[var(--ink-primary)] truncate">
                  {m.email}
                </span>
                {m.name && (
                  <span className="text-[var(--ink-secondary)] truncate">
                    {m.name}
                  </span>
                )}
              </div>
            ))}
          </div>
        </div>
      </Dialog>
    </div>
  );
}
