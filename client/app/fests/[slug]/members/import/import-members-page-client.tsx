"use client";

import React, { useEffect, useMemo, useRef, useState } from "react";
import Link from "next/link";
import { useRouter } from "next/navigation";
import {
  AlertCircle,
  ArrowLeft,
  CheckCircle2,
  FileSpreadsheet,
  RotateCcw,
  Upload,
  XCircle,
} from "lucide-react";
import { useFestWorkspace } from "@/providers/fest-workspace-provider";
import { useFestGroups } from "@/hooks/fests/use-fest-roles";
import {
  useBulkAddFestMembers,
  useFestMembers,
} from "@/hooks/fests/use-fest-members";
import { apiErrorMessage } from "@/lib/utils";
import type {
  BulkAddMemberItem,
  BulkAddMembersResponse,
  GroupResponse,
} from "@/types/fests";
import { Alert } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Select } from "@/components/ui/select";
import { AdminTablePageSkeleton } from "@/components/ui/skeleton";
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
    .replace(/^\uFEFF/, "")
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
  rowNumber: number;
  email: string;
  name: string;
  rawRole: string;
  resolvedRoles: GroupResponse[];
  valid: boolean;
  reasons: string[];
  payload?: BulkAddMemberItem;
}

export default function ImportMembersPageClient() {
  const router = useRouter();
  const {
    slug,
    fest,
    isLoading: workspaceLoading,
    canAddMembers,
    canReadMembers,
    canReadRoles,
  } = useFestWorkspace();

  const membersHref = `/fests/${encodeURIComponent(slug)}/members`;

  useEffect(() => {
    if (!workspaceLoading && fest && !canAddMembers) {
      router.replace(canReadMembers ? membersHref : `/fests/${encodeURIComponent(slug)}`);
    }
  }, [workspaceLoading, fest, canAddMembers, canReadMembers, membersHref, slug, router]);

  const { data: members = [] } = useFestMembers(slug, {
    enabled: Boolean(fest) && canReadMembers,
  });

  const { data: groups = [] } = useFestGroups(slug, {
    enabled: Boolean(fest) && canReadRoles,
  });

  const bulkAddMembers = useBulkAddFestMembers(slug);
  const isPending = bulkAddMembers.isPending;

  const assignableGroups = useMemo(
    () => groups.filter((g) => !isOwnerGroup(g)),
    [groups]
  );

  const groupByName = useMemo(
    () => new Map(assignableGroups.map((g) => [g.name.trim().toLowerCase(), g])),
    [assignableGroups]
  );

  const existingEmailSet = useMemo(
    () => new Set(members.map((m) => m.email.trim().toLowerCase())),
    [members]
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
  const [isDragging, setIsDragging] = useState(false);

  const activeDefaultRoleIds = useMemo(
    () => defaultRoleIds ?? getDefaultGroupIds(assignableGroups),
    [defaultRoleIds, assignableGroups]
  );

  const defaultRoles = useMemo(
    () => assignableGroups.filter((g) => activeDefaultRoleIds.includes(g.id)),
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

  const readFile = (file: File) => {
    const reader = new FileReader();
    reader.onload = () => {
      if (typeof reader.result === "string") {
        applyCsvSource(reader.result, file.name);
      }
    };
    reader.readAsText(file);
  };

  const handleFileUpload = (e: React.ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0];
    e.target.value = "";
    if (!file) return;
    readFile(file);
  };

  const handleDrop = (e: React.DragEvent<HTMLDivElement>) => {
    e.preventDefault();
    setIsDragging(false);
    if (isPending) return;
    const file = e.dataTransfer.files?.[0];
    if (!file) return;
    readFile(file);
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

  const validatedRows = useMemo<ValidatedRow[]>(() => {
    if (table.rows.length === 0 || emailCol === "" || nameCol === "") return [];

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

      if (!name) {
        reasons.push("Missing display name");
      }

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
    const membersToAdd = validRows
      .map((r) => r.payload)
      .filter((p): p is BulkAddMemberItem => Boolean(p));

    if (membersToAdd.length === 0) return;
    setSubmitError(null);

    try {
      const res = await bulkAddMembers.mutateAsync({ members: membersToAdd });
      setResult(res);
    } catch (err) {
      setSubmitError(apiErrorMessage(err, "Bulk import failed."));
    }
  };

  if (workspaceLoading || !fest || !canAddMembers) {
    return <AdminTablePageSkeleton />;
  }

  const hasCsv = table.headers.length > 0;

  return (
    <div className="space-y-6 pb-16 font-sans">
      {/* Header */}
      <header className="flex flex-col sm:flex-row sm:items-center justify-between gap-4">
        <div className="space-y-1">
          <Link
            href={membersHref}
            className="inline-flex items-center gap-1.5 text-xs font-medium text-[var(--ink-secondary)] hover:text-[var(--ink-primary)] transition-colors"
          >
            <ArrowLeft className="h-3.5 w-3.5" />
            <span>Back to members</span>
          </Link>
          <h1 className="text-xl sm:text-2xl font-bold tracking-tight text-[var(--ink-primary)]">
            Bulk Import Members
          </h1>
          <p className="text-sm text-[var(--ink-secondary)]">
            Upload or paste any CSV, map columns to Email, Name, and Role, and
            verify rows before importing into {fest.name}.
          </p>
        </div>

        {hasCsv && !result && (
          <Button
            variant="ghost"
            size="sm"
            onClick={reset}
            disabled={isPending}
            className="h-9 px-3 text-xs gap-1.5 self-start sm:self-center text-[var(--ink-secondary)]"
          >
            <RotateCcw className="h-3.5 w-3.5" />
            <span>Start over</span>
          </Button>
        )}
      </header>

      {/* Result State */}
      {result ? (
        <div className="rounded-[16px] border border-[var(--card-line)] bg-[var(--card-solid)] p-6 space-y-5">
          <div className="grid grid-cols-1 sm:grid-cols-3 gap-3">
            <div className="rounded-[12px] border border-[var(--card-line)] bg-[var(--card-solid-subtle)] p-4">
              <p className="text-xs text-[var(--ink-secondary)]">Added</p>
              <p className="mt-1 text-2xl font-bold text-[var(--color-emerald)] tabular-nums">
                {result.added.length}
              </p>
            </div>
            <div className="rounded-[12px] border border-[var(--card-line)] bg-[var(--card-solid-subtle)] p-4">
              <p className="text-xs text-[var(--ink-secondary)]">Skipped</p>
              <p className="mt-1 text-2xl font-bold text-[var(--color-amber)] tabular-nums">
                {result.skipped.length}
              </p>
            </div>
            <div className="rounded-[12px] border border-[var(--card-line)] bg-[var(--card-solid-subtle)] p-4">
              <p className="text-xs text-[var(--ink-secondary)]">Errors</p>
              <p className="mt-1 text-2xl font-bold text-[var(--color-coral)] tabular-nums">
                {result.errors.length}
              </p>
            </div>
          </div>

          {result.added.length > 0 && (
            <div className="flex items-center gap-2 text-sm text-[var(--color-emerald)]">
              <CheckCircle2 className="h-4 w-4 shrink-0" />
              <span>
                Successfully imported {result.added.length}{" "}
                {result.added.length === 1 ? "member" : "members"}.
              </span>
            </div>
          )}

          {result.skipped.length > 0 && (
            <div className="space-y-2">
              <p className="text-xs font-semibold text-[var(--ink-primary)]">
                Skipped (already members):
              </p>
              <div className="flex flex-wrap gap-1.5">
                {result.skipped.map((em) => (
                  <Badge key={em} variant="subtle" size="sm">
                    {em}
                  </Badge>
                ))}
              </div>
            </div>
          )}

          {result.errors.length > 0 && (
            <div className="space-y-2">
              <p className="text-xs font-semibold text-[var(--color-coral)] flex items-center gap-1.5">
                <AlertCircle className="h-4 w-4" />
                <span>Server errors:</span>
              </p>
              <ul className="space-y-1.5 max-h-64 overflow-y-auto rounded-[12px] border border-[var(--card-line)] bg-[var(--card-solid-subtle)] p-3">
                {result.errors.map((errItem) => (
                  <li
                    key={`${errItem.index}-${errItem.email}`}
                    className="text-xs text-[var(--ink-secondary)]"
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

          <div className="flex items-center justify-end gap-2 pt-2 border-t border-[var(--card-line)]">
            <Button variant="outline" size="sm" onClick={reset}>
              Import more
            </Button>
            <Link href={membersHref}>
              <Button variant="primary" size="sm">
                Back to members
              </Button>
            </Link>
          </div>
        </div>
      ) : (
        <>
          {submitError && (
            <Alert variant="error" title="Import failed">
              {submitError}
            </Alert>
          )}

          {/* Step 1: Upload or paste CSV */}
          <section className="rounded-[16px] border border-[var(--card-line)] bg-[var(--card-solid)] p-5 space-y-4">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <h2 className="text-sm font-semibold text-[var(--ink-primary)]">
                1. Source CSV
              </h2>
              {fileName && (
                <span className="inline-flex items-center gap-1.5 text-xs text-[var(--ink-secondary)]">
                  <FileSpreadsheet className="h-3.5 w-3.5 text-[var(--color-blue)]" />
                  <span className="truncate max-w-[260px]">{fileName}</span>
                </span>
              )}
            </div>

            <div className="grid grid-cols-1 lg:grid-cols-5 gap-4">
              {/* Dropzone */}
              <div
                onDragOver={(e) => {
                  e.preventDefault();
                  setIsDragging(true);
                }}
                onDragLeave={() => setIsDragging(false)}
                onDrop={handleDrop}
                onClick={() => !isPending && fileInputRef.current?.click()}
                role="button"
                tabIndex={0}
                onKeyDown={(e) => {
                  if ((e.key === "Enter" || e.key === " ") && !isPending) {
                    e.preventDefault();
                    fileInputRef.current?.click();
                  }
                }}
                className={`lg:col-span-2 flex flex-col items-center justify-center rounded-[12px] border border-dashed px-4 py-8 text-center transition-colors cursor-pointer ${
                  isDragging
                    ? "border-[var(--color-blue)] bg-[var(--color-blue)]/5"
                    : "border-[var(--card-line)] bg-[var(--card-solid-subtle)]/50 hover:border-[var(--ink-tertiary)]"
                }`}
              >
                <input
                  ref={fileInputRef}
                  type="file"
                  accept=".csv,text/csv"
                  onChange={handleFileUpload}
                  className="hidden"
                />
                <Upload className="h-5 w-5 text-[var(--ink-secondary)] mb-2" />
                <p className="text-xs font-medium text-[var(--ink-primary)]">
                  {fileName ? "Replace CSV file" : "Drop a CSV file or click to browse"}
                </p>
                <p className="mt-1 text-[11px] text-[var(--ink-tertiary)]">
                  First row should contain column headers
                </p>
              </div>

              {/* Raw Text Paste */}
              <div className="lg:col-span-3">
                <Textarea
                  label="Or paste CSV data"
                  rows={6}
                  placeholder={
                    "Email Address,Full Name,Role\nalice@college.edu,Alice Smith,organiser\nbob@college.edu,Bob Jones,volunteer"
                  }
                  value={csvText}
                  onChange={(e) => applyCsvSource(e.target.value)}
                  disabled={isPending}
                  className="font-mono text-xs"
                />
              </div>
            </div>
          </section>

          {/* Step 2: Column Mapping */}
          {hasCsv && (
            <section className="rounded-[16px] border border-[var(--card-line)] bg-[var(--card-solid)] p-5 space-y-4">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <h2 className="text-sm font-semibold text-[var(--ink-primary)]">
                  2. Map Columns
                </h2>
                <span className="text-xs text-[var(--ink-tertiary)] tabular-nums">
                  {table.headers.length} columns · {table.rows.length} rows
                </span>
              </div>

              <div className="grid grid-cols-1 sm:grid-cols-3 gap-3">
                <Select
                  label="Email *"
                  value={emailCol}
                  onChange={(e) => setEmailCol(e.target.value)}
                  options={columnOptions}
                  disabled={isPending}
                  className="h-9 text-xs"
                />
                <Select
                  label="Name *"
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

              <div className="pt-3 border-t border-[var(--card-line)] max-w-xs">
                <Select
                  label="Fallback role (when Role cell is blank)"
                  value={activeDefaultRoleIds[0] ?? ""}
                  onChange={(e) => {
                    setDefaultRoleIds(e.target.value ? [e.target.value] : []);
                  }}
                  options={[
                    { value: "", label: "— No fallback role —" },
                    ...assignableGroups.map((group) => ({
                      value: group.id,
                      label:
                        group.name.charAt(0).toUpperCase() + group.name.slice(1),
                    })),
                  ]}
                  disabled={isPending}
                  className="h-9 text-xs"
                />
              </div>
            </section>
          )}

          {hasCsv && (emailCol === "" || nameCol === "") && (
            <Alert variant="warning" title="Map required columns">
              Choose which CSV columns contain email addresses and display names
              to validate rows.
            </Alert>
          )}

          {/* Step 3: Full-Width Validation Preview */}
          {validatedRows.length > 0 && (
            <section className="rounded-[16px] border border-[var(--card-line)] bg-[var(--card-solid)] p-5 space-y-4">
              <div className="flex flex-wrap items-center justify-between gap-3">
                <h2 className="text-sm font-semibold text-[var(--ink-primary)]">
                  3. Review &amp; Validate
                </h2>

                <div className="flex flex-wrap items-center gap-1.5">
                  <button
                    type="button"
                    onClick={() => setPreviewFilter("all")}
                    className={`rounded-full border px-3 py-1 text-xs font-medium transition-colors cursor-pointer ${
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
                    className={`inline-flex items-center gap-1 rounded-full border px-3 py-1 text-xs font-medium transition-colors cursor-pointer ${
                      previewFilter === "valid"
                        ? "border-[var(--color-emerald)] bg-[var(--color-emerald)]/10 text-[var(--color-emerald)]"
                        : "border-[var(--card-line)] bg-[var(--card-solid-subtle)] text-[var(--ink-secondary)] hover:text-[var(--ink-primary)]"
                    }`}
                  >
                    <CheckCircle2 className="h-3.5 w-3.5" />
                    <span>Pass ({validRows.length})</span>
                  </button>
                  <button
                    type="button"
                    onClick={() => setPreviewFilter("failed")}
                    className={`inline-flex items-center gap-1 rounded-full border px-3 py-1 text-xs font-medium transition-colors cursor-pointer ${
                      previewFilter === "failed"
                        ? "border-[var(--color-coral)] bg-[var(--color-coral)]/10 text-[var(--color-coral)]"
                        : "border-[var(--card-line)] bg-[var(--card-solid-subtle)] text-[var(--ink-secondary)] hover:text-[var(--ink-primary)]"
                    }`}
                  >
                    <XCircle className="h-3.5 w-3.5" />
                    <span>Won&apos;t pass ({failedRows.length})</span>
                  </button>
                </div>
              </div>

              <div className="overflow-x-auto max-h-[520px] overflow-y-auto rounded-[12px] border border-[var(--card-line)]">
                <table className="w-full text-left text-xs border-collapse">
                  <thead className="sticky top-0 bg-[var(--card-solid-subtle)] border-b border-[var(--card-line)] text-[var(--ink-secondary)]">
                    <tr>
                      <th className="px-3 py-2.5 font-semibold w-12">#</th>
                      <th className="px-3 py-2.5 font-semibold">Email</th>
                      <th className="px-3 py-2.5 font-semibold">Name</th>
                      <th className="px-3 py-2.5 font-semibold">Role</th>
                      <th className="px-3 py-2.5 font-semibold">Status</th>
                    </tr>
                  </thead>
                  <tbody className="divide-y divide-[var(--card-line)]">
                    {visibleRows.length === 0 ? (
                      <tr>
                        <td
                          colSpan={5}
                          className="px-3 py-10 text-center text-[var(--ink-tertiary)]"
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
                          <td className="px-3 py-2.5 font-mono text-[var(--ink-tertiary)] tabular-nums">
                            {row.rowNumber}
                          </td>
                          <td className="px-3 py-2.5 font-medium text-[var(--ink-primary)]">
                            {row.email || (
                              <span className="italic text-[var(--ink-tertiary)]">
                                empty
                              </span>
                            )}
                          </td>
                          <td className="px-3 py-2.5 text-[var(--ink-secondary)]">
                            {row.name || "—"}
                          </td>
                          <td className="px-3 py-2.5">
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
                          <td className="px-3 py-2.5">
                            {row.valid ? (
                              <span className="inline-flex items-center gap-1 font-medium text-[var(--color-emerald)]">
                                <CheckCircle2 className="h-3.5 w-3.5 shrink-0" />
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
            </section>
          )}

          {/* Bottom Action Bar */}
          <div className="sticky bottom-4 z-20 flex flex-wrap items-center justify-between gap-3 rounded-[14px] border border-[var(--card-line)] bg-[var(--card-solid)]/95 px-4 py-3 shadow-[var(--shadow-container)] backdrop-blur-sm">
            <div className="text-xs text-[var(--ink-secondary)] tabular-nums">
              {validatedRows.length > 0 ? (
                <span>
                  <span className="font-semibold text-[var(--color-emerald)]">
                    {validRows.length} ready to import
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
              <Link href={membersHref}>
                <Button variant="outline" size="sm" type="button" disabled={isPending}>
                  Cancel
                </Button>
              </Link>
              <Button
                variant="primary"
                size="sm"
                type="button"
                onClick={() => void handleImport()}
                disabled={validRows.length === 0 || emailCol === "" || nameCol === ""}
                isLoading={isPending}
              >
                Import {validRows.length > 0 ? `${validRows.length} ` : ""}
                {validRows.length === 1 ? "Member" : "Members"}
              </Button>
            </div>
          </div>
        </>
      )}
    </div>
  );
}
