"use client";

import React, { useMemo, useRef, useState } from "react";
import {
  AlertCircle,
  Check,
  CheckCircle2,
  Download,
  FileSpreadsheet,
  Upload,
  XCircle,
} from "lucide-react";
import type {
  BulkAddMemberItem,
  BulkAddMembersRequest,
  BulkAddMembersResponse,
  GroupResponse,
} from "@/types/fests";
import { apiErrorMessage } from "@/lib/utils";
import { Alert } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Dialog } from "@/components/ui/dialog";
import { Select } from "@/components/ui/select";
import { Textarea } from "@/components/ui/textarea";

const EMAIL_REGEX = /^[^\s@]+@[^\s@]+\.[^\s@]+$/;

function isOwnerGroup(g: GroupResponse): boolean {
  return g.is_system && g.name.toLowerCase() === "owner";
}

function getDefaultGroupIds(assignableGroups: GroupResponse[]): string[] {
  if (assignableGroups.length === 0) return [];
  const organiser = assignableGroups.find((g) => g.is_organiser);
  return organiser ? [organiser.id] : [assignableGroups[0].id];
}

/** Splits a single CSV line, respecting double-quoted cells and escaped quotes (""). */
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

interface ParsedCsvTable {
  headers: string[];
  rows: string[][];
}

function parseCsvTable(raw: string): ParsedCsvTable {
  const lines = raw
    .replace(/^\uFEFF/, "") // Strip UTF-8 BOM if present
    .split(/\r?\n/)
    .map((l) => l.trim())
    .filter(Boolean);

  if (lines.length === 0) {
    return { headers: [], rows: [] };
  }

  const headers = parseCsvLine(lines[0]).map((h, i) => h || `Column ${i + 1}`);
  const rows = lines.slice(1).map((line) => parseCsvLine(line));
  return { headers, rows };
}

function autoMatchColumn(headers: string[], aliases: string[]): string {
  const lower = headers.map((h) => h.trim().toLowerCase());
  for (const alias of aliases) {
    const exact = lower.findIndex((h) => h === alias);
    if (exact !== -1) return String(exact);
  }
  for (const alias of aliases) {
    const partial = lower.findIndex((h) => h.includes(alias));
    if (partial !== -1) return String(partial);
  }
  return "";
}

interface ValidatedRow {
  rowNumber: number; // 1-based CSV data row (line 2 = row 1)
  email: string;
  name: string;
  rawRole: string;
  resolvedRoles: GroupResponse[];
  valid: boolean;
  reasons: string[];
  payload?: BulkAddMemberItem;
}

export function BulkImportMembersDialog({
  open,
  onClose,
  groups,
  existingEmails = [],
  onSubmit,
  isPending,
}: {
  open: boolean;
  onClose: () => void;
  groups: GroupResponse[];
  existingEmails?: string[];
  onSubmit: (payload: BulkAddMembersRequest) => Promise<BulkAddMembersResponse>;
  isPending: boolean;
}) {
  const assignableGroups = useMemo(
    () => groups.filter((g) => !isOwnerGroup(g)),
    [groups]
  );

  const groupByName = useMemo(
    () =>
      new Map(assignableGroups.map((g) => [g.name.trim().toLowerCase(), g])),
    [assignableGroups]
  );

  const existingEmailSet = useMemo(
    () => new Set(existingEmails.map((e) => e.trim().toLowerCase())),
    [existingEmails]
  );

  const fileInputRef = useRef<HTMLInputElement>(null);
  const [fileName, setFileName] = useState<string | null>(null);
  const [csvText, setCsvText] = useState("");
  const [emailCol, setEmailCol] = useState<string>("");
  const [nameCol, setNameCol] = useState<string>("");
  const [roleCol, setRoleCol] = useState<string>("");
  const [defaultRoleIds, setDefaultRoleIds] = useState<string[] | null>(null);
  const [previewFilter, setPreviewFilter] = useState<"all" | "valid" | "failed">("all");
  const [submitError, setSubmitError] = useState<string | null>(null);
  const [result, setResult] = useState<BulkAddMembersResponse | null>(null);

  const activeDefaultRoleIds = useMemo(
    () => defaultRoleIds ?? getDefaultGroupIds(assignableGroups),
    [defaultRoleIds, assignableGroups]
  );

  const defaultRoles = useMemo(
    () =>
      assignableGroups.filter((g) => activeDefaultRoleIds.includes(g.id)),
    [assignableGroups, activeDefaultRoleIds]
  );

  const table = useMemo(() => parseCsvTable(csvText), [csvText]);

  const applyCsvSource = (text: string, uploadedName?: string) => {
    setCsvText(text);
    setFileName(uploadedName ?? null);
    setResult(null);
    setSubmitError(null);
    setPreviewFilter("all");

    const parsed = parseCsvTable(text);
    setEmailCol(
      autoMatchColumn(parsed.headers, ["email", "e-mail", "mail", "email address"])
    );
    setNameCol(
      autoMatchColumn(parsed.headers, ["name", "full name", "full_name", "member"])
    );
    setRoleCol(
      autoMatchColumn(parsed.headers, ["role", "roles", "group", "groups"])
    );
  };

  const reset = () => {
    setFileName(null);
    setCsvText("");
    setEmailCol("");
    setNameCol("");
    setRoleCol("");
    setDefaultRoleIds(null);
    setPreviewFilter("all");
    setSubmitError(null);
    setResult(null);
  };

  const handleClose = () => {
    if (isPending) return;
    reset();
    onClose();
  };

  const handleFileUpload = (e: React.ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0];
    e.target.value = "";
    if (!file) return;
    const reader = new FileReader();
    reader.onload = () => {
      if (typeof reader.result === "string") {
        applyCsvSource(reader.result, file.name);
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
      "Email Address,Full Name,Role",
      `alice@college.edu,Alice Smith,${sampleRole}`,
      "bob@college.edu,Bob Jones,volunteer",
      "charlie@college.edu,Charlie Brown,",
    ].join("\n");
    const blob = new Blob([sample], { type: "text/csv;charset=utf-8;" });
    const url = URL.createObjectURL(blob);
    const a = document.createElement("a");
    a.href = url;
    a.download = "fest-members-sample.csv";
    a.click();
    URL.revokeObjectURL(url);
  };

  const toggleDefaultRole = (id: string) => {
    setDefaultRoleIds((prev) => {
      const current = prev ?? activeDefaultRoleIds;
      return current.includes(id)
        ? current.filter((x) => x !== id)
        : [...current, id];
    });
  };

  // Validate every row on the frontend before sending to the backend
  const validatedRows = useMemo<ValidatedRow[]>(() => {
    if (table.rows.length === 0 || emailCol === "") return [];

    const eIdx = Number(emailCol);
    const nIdx = nameCol === "" ? -1 : Number(nameCol);
    const rIdx = roleCol === "" ? -1 : Number(roleCol);

    const seenEmails = new Map<string, number>();

    return table.rows.map((cells, i) => {
      const rowNumber = i + 1;
      const email = (cells[eIdx] ?? "").trim().toLowerCase();
      const name = nIdx >= 0 ? (cells[nIdx] ?? "").trim() : "";
      const rawRole = rIdx >= 0 ? (cells[rIdx] ?? "").trim() : "";
      const reasons: string[] = [];

      // 1. Email validation
      if (!email) {
        reasons.push("Missing email");
      } else if (!EMAIL_REGEX.test(email)) {
        reasons.push("Invalid email format");
      } else {
        const firstSeen = seenEmails.get(email);
        if (firstSeen !== undefined) {
          reasons.push(`Duplicate email in CSV (row ${firstSeen})`);
        } else {
          seenEmails.set(email, rowNumber);
          if (existingEmailSet.has(email)) {
            reasons.push("Already a member of this fest");
          }
        }
      }

      // 2. Role resolution & validation (plaintext -> UUID)
      let resolvedRoles: GroupResponse[] = [];
      if (rawRole) {
        const tokens = rawRole
          .split(/[;|]/)
          .map((t) => t.trim())
          .filter(Boolean);

        const unknownRoles: string[] = [];
        const matchedMap = new Map<string, GroupResponse>();

        for (const token of tokens) {
          const lower = token.toLowerCase();
          if (lower === "owner") {
            reasons.push('Role "owner" cannot be assigned');
            continue;
          }
          const found = groupByName.get(lower);
          if (!found) {
            unknownRoles.push(token);
          } else {
            matchedMap.set(found.id, found);
          }
        }

        if (unknownRoles.length > 0) {
          reasons.push(
            `Unknown ${unknownRoles.length === 1 ? "role" : "roles"}: ${unknownRoles
              .map((r) => `"${r}"`)
              .join(", ")}`
          );
        }
        resolvedRoles = Array.from(matchedMap.values());
      } else {
        if (defaultRoles.length > 0) {
          resolvedRoles = defaultRoles;
        } else {
          reasons.push("No role specified and no default role selected");
        }
      }

      const valid = reasons.length === 0;
      return {
        rowNumber,
        email,
        name,
        rawRole,
        resolvedRoles,
        valid,
        reasons,
        payload: valid
          ? {
              email,
              name: name || undefined,
              role_ids: resolvedRoles.map((r) => r.id),
            }
          : undefined,
      };
    });
  }, [table.rows, emailCol, nameCol, roleCol, existingEmailSet, groupByName, defaultRoles]);

  const validRows = useMemo(
    () => validatedRows.filter((r) => r.valid),
    [validatedRows]
  );
  const failedRows = useMemo(
    () => validatedRows.filter((r) => !r.valid),
    [validatedRows]
  );

  const visibleRows = useMemo(() => {
    if (previewFilter === "valid") return validRows;
    if (previewFilter === "failed") return failedRows;
    return validatedRows;
  }, [previewFilter, validatedRows, validRows, failedRows]);

  const columnOptions = useMemo(
    () => [
      { value: "", label: "— Not mapped —" },
      ...table.headers.map((h, i) => ({
        value: String(i),
        label: h,
      })),
    ],
    [table.headers]
  );

  const handleImport = async () => {
    const members = validRows
      .map((r) => r.payload)
      .filter((p): p is BulkAddMemberItem => Boolean(p));

    if (members.length === 0) return;
    setSubmitError(null);

    try {
      const res = await onSubmit({ members });
      setResult(res);
    } catch (err) {
      setSubmitError(apiErrorMessage(err, "Bulk import failed."));
    }
  };

  const hasCsv = table.headers.length > 0;

  return (
    <Dialog
      open={open}
      onClose={handleClose}
      title="Bulk Import Members"
      description="Upload or paste any CSV, map your columns to Email, Name, and Role, and review row validation before importing."
      className="max-w-2xl"
      footer={
        result ? (
          <div className="flex justify-end gap-2">
            <Button variant="primary" size="sm" onClick={handleClose}>
              Done
            </Button>
          </div>
        ) : (
          <div className="flex w-full items-center justify-between gap-2">
            <div className="text-[11px] text-[var(--ink-secondary)] tabular-nums">
              {validatedRows.length > 0 ? (
                <span>
                  <span className="font-semibold text-[var(--color-emerald)]">
                    {validRows.length} will pass
                  </span>
                  {failedRows.length > 0 && (
                    <>
                      {" · "}
                      <span className="font-semibold text-[var(--color-coral)]">
                        {failedRows.length} will be skipped
                      </span>
                    </>
                  )}
                </span>
              ) : (
                <span>Upload or paste a CSV to begin</span>
              )}
            </div>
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
                onClick={() => void handleImport()}
                disabled={validRows.length === 0 || emailCol === ""}
                isLoading={isPending}
              >
                Import {validRows.length > 0 ? `${validRows.length} ` : ""}
                {validRows.length === 1 ? "Member" : "Members"}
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
                Successfully imported {result.added.length}{" "}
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
                <span>Server errors:</span>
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
        <div className="space-y-4 font-sans text-xs">
          {submitError && (
            <Alert variant="error" title="Import failed">
              {submitError}
            </Alert>
          )}

          {/* Step 1: Upload or paste CSV */}
          <div className="space-y-2">
            <div className="flex flex-wrap items-center justify-between gap-2">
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
                  <span>{fileName ? "Replace CSV" : "Upload CSV"}</span>
                </Button>
                <Button
                  type="button"
                  variant="ghost"
                  size="sm"
                  onClick={handleDownloadSample}
                  className="h-8 text-xs gap-1.5 text-[var(--ink-secondary)]"
                >
                  <Download className="h-3.5 w-3.5" />
                  <span>Sample CSV</span>
                </Button>
              </div>

              {fileName && (
                <span className="inline-flex items-center gap-1.5 text-[11px] text-[var(--ink-secondary)]">
                  <FileSpreadsheet className="h-3.5 w-3.5 text-[var(--color-blue)]" />
                  <span className="truncate max-w-[180px]">{fileName}</span>
                </span>
              )}
            </div>

            <Textarea
              label="CSV Data (first row = headers)"
              rows={4}
              placeholder={
                "Email Address,Full Name,Role\nalice@college.edu,Alice Smith,organiser\nbob@college.edu,Bob Jones,volunteer"
              }
              value={csvText}
              onChange={(e) => applyCsvSource(e.target.value)}
              disabled={isPending}
              className="font-mono text-[11px]"
            />
          </div>

          {/* Step 2: Column Mapping */}
          {hasCsv && (
            <div className="space-y-3 rounded-[12px] border border-[var(--card-line)] bg-[var(--card-solid-subtle)]/50 p-3.5">
              <div className="flex items-center justify-between gap-2">
                <span className="text-[11px] font-bold uppercase tracking-wider text-[var(--ink-secondary)]">
                  Map CSV Columns
                </span>
                <span className="text-[11px] text-[var(--ink-tertiary)]">
                  {table.headers.length} headers · {table.rows.length} rows
                </span>
              </div>

              <div className="grid grid-cols-1 sm:grid-cols-3 gap-2.5">
                <Select
                  label="Email *"
                  value={emailCol}
                  onChange={(e) => setEmailCol(e.target.value)}
                  options={columnOptions}
                  disabled={isPending}
                  className="h-9 text-xs"
                />
                <Select
                  label="Name (optional)"
                  value={nameCol}
                  onChange={(e) => setNameCol(e.target.value)}
                  options={columnOptions}
                  disabled={isPending}
                  className="h-9 text-xs"
                />
                <Select
                  label="Role (plaintext)"
                  value={roleCol}
                  onChange={(e) => setRoleCol(e.target.value)}
                  options={columnOptions}
                  disabled={isPending}
                  className="h-9 text-xs"
                />
              </div>

              {/* Default fallback role picker */}
              <div className="space-y-1.5 pt-1 border-t border-[var(--card-line)]">
                <div className="flex flex-wrap items-center justify-between gap-1">
                  <span className="text-[11px] font-semibold text-[var(--ink-primary)]">
                    Fallback role (used when a row&apos;s Role cell is blank)
                  </span>
                  <span className="text-[11px] text-[var(--ink-tertiary)]">
                    Available:{" "}
                    {assignableGroups.map((g) => g.name).join(", ") || "none"}
                  </span>
                </div>
                <div className="flex flex-wrap gap-1.5">
                  {assignableGroups.map((group) => {
                    const selected = activeDefaultRoleIds.includes(group.id);
                    return (
                      <button
                        key={group.id}
                        type="button"
                        disabled={isPending}
                        onClick={() => toggleDefaultRole(group.id)}
                        className={`inline-flex items-center gap-1.5 rounded-full border px-2.5 py-1 text-[11px] font-medium capitalize transition-colors cursor-pointer disabled:opacity-50 ${
                          selected
                            ? "border-[var(--color-blue)] bg-[var(--color-blue)]/10 text-[var(--color-blue)]"
                            : "border-[var(--card-line)] bg-[var(--card-solid)] text-[var(--ink-secondary)] hover:text-[var(--ink-primary)]"
                        }`}
                      >
                        {selected && <Check className="h-3 w-3" />}
                        <span>{group.name}</span>
                      </button>
                    );
                  })}
                </div>
              </div>
            </div>
          )}

          {/* Step 3: Pre-flight Validation Summary & Row Preview */}
          {hasCsv && emailCol === "" && (
            <Alert variant="warning" title="Select an Email column">
              Choose which CSV column contains email addresses to validate rows.
            </Alert>
          )}

          {validatedRows.length > 0 && (
            <div className="space-y-2.5">
              {/* Summary Bar + Filter Tabs */}
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="flex items-center gap-2">
                  <button
                    type="button"
                    onClick={() => setPreviewFilter("all")}
                    className={`rounded-full border px-2.5 py-1 text-[11px] font-medium transition-colors cursor-pointer ${
                      previewFilter === "all"
                        ? "border-[var(--color-blue)] bg-[var(--color-blue)]/10 text-[var(--color-blue)]"
                        : "border-[var(--card-line)] bg-[var(--card-solid-subtle)] text-[var(--ink-secondary)] hover:text-[var(--ink-primary)]"
                    }`}
                  >
                    All ({validatedRows.length})
                  </button>
                  <button
                    type="button"
                    onClick={() => setPreviewFilter("valid")}
                    className={`inline-flex items-center gap-1 rounded-full border px-2.5 py-1 text-[11px] font-medium transition-colors cursor-pointer ${
                      previewFilter === "valid"
                        ? "border-[var(--color-emerald)] bg-[var(--color-emerald)]/10 text-[var(--color-emerald)]"
                        : "border-[var(--card-line)] bg-[var(--card-solid-subtle)] text-[var(--ink-secondary)] hover:text-[var(--ink-primary)]"
                    }`}
                  >
                    <CheckCircle2 className="h-3 w-3" />
                    <span>Pass ({validRows.length})</span>
                  </button>
                  <button
                    type="button"
                    onClick={() => setPreviewFilter("failed")}
                    className={`inline-flex items-center gap-1 rounded-full border px-2.5 py-1 text-[11px] font-medium transition-colors cursor-pointer ${
                      previewFilter === "failed"
                        ? "border-[var(--color-coral)] bg-[var(--color-coral)]/10 text-[var(--color-coral)]"
                        : "border-[var(--card-line)] bg-[var(--card-solid-subtle)] text-[var(--ink-secondary)] hover:text-[var(--ink-primary)]"
                    }`}
                  >
                    <XCircle className="h-3 w-3" />
                    <span>Won&apos;t pass ({failedRows.length})</span>
                  </button>
                </div>
              </div>

              {/* Row Validation Table */}
              <div className="max-h-56 overflow-y-auto rounded-[12px] border border-[var(--card-line)] bg-[var(--card-solid)]">
                <table className="w-full text-left text-[11px] border-collapse">
                  <thead className="sticky top-0 bg-[var(--card-solid-subtle)] border-b border-[var(--card-line)] text-[var(--ink-secondary)]">
                    <tr>
                      <th className="px-2.5 py-2 font-semibold w-10">#</th>
                      <th className="px-2.5 py-2 font-semibold">Email</th>
                      <th className="px-2.5 py-2 font-semibold">Name</th>
                      <th className="px-2.5 py-2 font-semibold">Role</th>
                      <th className="px-2.5 py-2 font-semibold">Status</th>
                    </tr>
                  </thead>
                  <tbody className="divide-y divide-[var(--card-line)]">
                    {visibleRows.length === 0 ? (
                      <tr>
                        <td
                          colSpan={5}
                          className="px-3 py-6 text-center text-[var(--ink-tertiary)]"
                        >
                          No rows in this filter.
                        </td>
                      </tr>
                    ) : (
                      visibleRows.map((row) => (
                        <tr
                          key={row.rowNumber}
                          className={
                            row.valid ? "" : "bg-[var(--color-coral-dim)]/30"
                          }
                        >
                          <td className="px-2.5 py-2 font-mono text-[var(--ink-tertiary)] tabular-nums">
                            {row.rowNumber}
                          </td>
                          <td className="px-2.5 py-2 font-medium text-[var(--ink-primary)] max-w-[160px] truncate">
                            {row.email || (
                              <span className="italic text-[var(--ink-tertiary)]">
                                empty
                              </span>
                            )}
                          </td>
                          <td className="px-2.5 py-2 text-[var(--ink-secondary)] max-w-[110px] truncate">
                            {row.name || "—"}
                          </td>
                          <td className="px-2.5 py-2">
                            {row.resolvedRoles.length > 0 ? (
                              <div className="flex flex-wrap gap-1">
                                {row.resolvedRoles.map((g) => (
                                  <Badge
                                    key={g.id}
                                    variant="subtle"
                                    size="sm"
                                    className="capitalize"
                                  >
                                    {g.name}
                                  </Badge>
                                ))}
                              </div>
                            ) : row.rawRole ? (
                              <span className="font-mono text-[var(--color-coral)]">
                                {row.rawRole}
                              </span>
                            ) : (
                              <span className="text-[var(--ink-tertiary)]">
                                —
                              </span>
                            )}
                          </td>
                          <td className="px-2.5 py-2">
                            {row.valid ? (
                              <span className="inline-flex items-center gap-1 font-medium text-[var(--color-emerald)]">
                                <CheckCircle2 className="h-3 w-3 shrink-0" />
                                <span>Ready</span>
                              </span>
                            ) : (
                              <span className="text-[var(--color-coral)] font-medium">
                                {row.reasons.join("; ")}
                              </span>
                            )}
                          </td>
                        </tr>
                      ))
                    )}
                  </tbody>
                </table>
              </div>
            </div>
          )}
        </div>
      )}
    </Dialog>
  );
}
