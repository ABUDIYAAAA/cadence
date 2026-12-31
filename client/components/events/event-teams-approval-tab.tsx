"use client";

import React, { useMemo, useState } from "react";
import { CheckCircle2, ShieldCheck, XCircle } from "lucide-react";
import { useBulkApproveTeams } from "@/hooks/events/use-event-management";
import { autoMatchColumn, parseCsvTable } from "@/lib/csv-parser";
import { useToast } from "@/providers/toast-provider";
import { apiErrorMessage } from "@/lib/utils";
import type { BulkApproveTeamsResponse } from "@/types/events";
import { Alert } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  CsvColumnMapper,
  type CsvColumnField,
} from "@/components/ui/csv-column-mapper";

const APPROVAL_FIELDS: CsvColumnField[] = [
  { key: "team_name", label: "Team Name" },
  { key: "leader_email", label: "Leader Email" },
  { key: "email", label: "Member Email" },
];

export function EventTeamsApprovalTab({
  festSlug,
  eventSlug,
  teamsRequireApproval,
  canManage,
}: {
  festSlug: string;
  eventSlug: string;
  teamsRequireApproval: boolean;
  canManage: boolean;
}) {
  const toast = useToast();
  const bulkApprove = useBulkApproveTeams(festSlug, eventSlug);

  const [csvText, setCsvText] = useState("");
  const [fileName, setFileName] = useState<string | null>(null);
  const [mapping, setMapping] = useState<Record<string, string>>({
    team_name: "",
    leader_email: "",
    email: "",
  });
  const [error, setError] = useState<string | null>(null);
  const [result, setResult] = useState<BulkApproveTeamsResponse | null>(null);

  const table = useMemo(() => parseCsvTable(csvText), [csvText]);

  const hasAnyColumnMapped = Boolean(
    mapping.team_name || mapping.leader_email || mapping.email
  );

  const identifiers = useMemo(() => {
    if (table.rows.length === 0 || !hasAnyColumnMapped) return [];
    const tIdx = mapping.team_name ? Number(mapping.team_name) : -1;
    const lIdx = mapping.leader_email ? Number(mapping.leader_email) : -1;
    const eIdx = mapping.email ? Number(mapping.email) : -1;

    return table.rows
      .map((cells) => ({
        team_name: tIdx >= 0 ? (cells[tIdx] ?? "").trim() : undefined,
        leader_email: lIdx >= 0 ? (cells[lIdx] ?? "").trim() : undefined,
        email: eIdx >= 0 ? (cells[eIdx] ?? "").trim() : undefined,
      }))
      .filter((id) => id.team_name || id.leader_email || id.email);
  }, [table.rows, mapping, hasAnyColumnMapped]);

  const handleSourceChange = (text: string, uploadedName?: string) => {
    setCsvText(text);
    setFileName(uploadedName ?? null);
    setError(null);
    setResult(null);
    const parsed = parseCsvTable(text);
    setMapping({
      team_name: autoMatchColumn(parsed.headers, [
        "team_name",
        "team name",
        "team",
      ]),
      leader_email: autoMatchColumn(parsed.headers, [
        "leader_email",
        "leader email",
        "leader",
      ]),
      email: autoMatchColumn(parsed.headers, [
        "email",
        "member_email",
        "member email",
        "e-mail",
      ]),
    });
  };

  const handleApprove = async () => {
    if (identifiers.length === 0) return;
    setError(null);
    setResult(null);
    try {
      const res = await bulkApprove.mutateAsync(identifiers);
      setResult(res);
      toast.success(
        `Approved ${res.approved_count} team${res.approved_count === 1 ? "" : "s"}.`,
        "Bulk approval complete"
      );
    } catch (err) {
      setError(apiErrorMessage(err, "Failed to bulk approve teams."));
    }
  };

  return (
    <div className="space-y-5 font-sans">
      {!teamsRequireApproval && (
        <Alert variant="info" title="Manual team approval is currently off">
          You can still upload a CSV here whenever you enable{" "}
          <strong>Require approval</strong> in the Details tab under
          Participation &amp; Teams.
        </Alert>
      )}

      <section className="rounded-[16px] border border-[var(--card-line)] bg-[var(--card-solid)] p-5 space-y-4">
        <div>
          <h2 className="text-sm font-semibold text-[var(--ink-primary)] flex items-center gap-2">
            <ShieldCheck className="h-4 w-4 text-[var(--ink-secondary)]" />
            <span>Bulk approve teams via CSV</span>
          </h2>
          <p className="text-xs text-[var(--ink-secondary)] mt-0.5">
            Upload or paste a CSV containing team names, team leader emails, or
            member emails — map whichever columns you have to approve matching
            pending teams in one go.
          </p>
        </div>

        {error && (
          <Alert variant="error" title="Approval failed">
            {error}
          </Alert>
        )}

        <CsvColumnMapper
          csvText={csvText}
          fileName={fileName}
          table={table}
          fields={APPROVAL_FIELDS}
          mapping={mapping}
          onSourceChange={handleSourceChange}
          onMappingChange={(key, col) =>
            setMapping((prev) => ({ ...prev, [key]: col }))
          }
          disabled={!canManage || bulkApprove.isPending}
          placeholder={
            "Team Name,Leader Email,Member Email\nByte Force,alice@college.edu,bob@college.edu"
          }
        />

        {table.headers.length > 0 && !hasAnyColumnMapped && (
          <Alert variant="warning" title="Map at least one column">
            Choose Team Name, Leader Email, or Member Email so we know how to
            match pending teams.
          </Alert>
        )}

        {canManage && (
          <div className="flex items-center justify-between gap-3 pt-1">
            <span className="text-xs text-[var(--ink-secondary)] tabular-nums">
              {identifiers.length > 0
                ? `${identifiers.length} row${identifiers.length === 1 ? "" : "s"} ready to match`
                : "Upload or paste a CSV to begin"}
            </span>
            <Button
              type="button"
              variant="primary"
              size="sm"
              disabled={identifiers.length === 0 || !hasAnyColumnMapped}
              isLoading={bulkApprove.isPending}
              onClick={() => void handleApprove()}
              className="h-9 px-4 text-xs"
            >
              Approve matching teams
            </Button>
          </div>
        )}
      </section>

      {result && (
        <section className="rounded-[16px] border border-[var(--card-line)] bg-[var(--card-solid)] p-5 space-y-4">
          <div className="grid grid-cols-2 sm:grid-cols-4 gap-3">
            <div className="rounded-[10px] border border-[var(--card-line)] bg-[var(--card-solid-subtle)] p-3">
              <p className="text-[11px] text-[var(--ink-secondary)]">Approved</p>
              <p className="text-xl font-bold text-[var(--color-emerald)] tabular-nums">
                {result.approved_count}
              </p>
            </div>
            <div className="rounded-[10px] border border-[var(--card-line)] bg-[var(--card-solid-subtle)] p-3">
              <p className="text-[11px] text-[var(--ink-secondary)]">Waitlisted</p>
              <p className="text-xl font-bold text-[var(--color-amber)] tabular-nums">
                {result.waitlisted_count}
              </p>
            </div>
            <div className="rounded-[10px] border border-[var(--card-line)] bg-[var(--card-solid-subtle)] p-3">
              <p className="text-[11px] text-[var(--ink-secondary)]">Skipped</p>
              <p className="text-xl font-bold text-[var(--ink-primary)] tabular-nums">
                {result.skipped_count}
              </p>
            </div>
            <div className="rounded-[10px] border border-[var(--card-line)] bg-[var(--card-solid-subtle)] p-3">
              <p className="text-[11px] text-[var(--ink-secondary)]">
                Not found / Errors
              </p>
              <p className="text-xl font-bold text-[var(--color-coral)] tabular-nums">
                {result.not_found_count + result.error_count}
              </p>
            </div>
          </div>

          {result.results.length > 0 && (
            <div className="overflow-x-auto max-h-72 overflow-y-auto rounded-[12px] border border-[var(--card-line)]">
              <table className="w-full text-left text-xs border-collapse">
                <thead className="sticky top-0 bg-[var(--card-solid-subtle)] border-b border-[var(--card-line)] text-[var(--ink-secondary)]">
                  <tr>
                    <th className="px-3 py-2 font-semibold">Identifier</th>
                    <th className="px-3 py-2 font-semibold">Matched Team</th>
                    <th className="px-3 py-2 font-semibold">Status</th>
                    <th className="px-3 py-2 font-semibold">Note</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-[var(--card-line)]">
                  {result.results.map((row, idx) => (
                    <tr key={`${row.identifier}-${idx}`}>
                      <td className="px-3 py-2 font-mono text-[11px] text-[var(--ink-primary)]">
                        {row.identifier}
                      </td>
                      <td className="px-3 py-2 text-[var(--ink-primary)]">
                        {row.team_name || "—"}
                      </td>
                      <td className="px-3 py-2">
                        {row.status === "approved" ? (
                          <Badge variant="emerald" size="sm" className="gap-1">
                            <CheckCircle2 className="h-3 w-3" />
                            <span>Approved</span>
                          </Badge>
                        ) : row.status === "waitlisted" ? (
                          <Badge variant="amber" size="sm">
                            Waitlisted
                          </Badge>
                        ) : row.status === "skipped" ? (
                          <Badge variant="subtle" size="sm">
                            Skipped
                          </Badge>
                        ) : (
                          <Badge variant="coral" size="sm" className="gap-1">
                            <XCircle className="h-3 w-3" />
                            <span className="capitalize">
                              {row.status.replace("_", " ")}
                            </span>
                          </Badge>
                        )}
                      </td>
                      <td className="px-3 py-2 text-[var(--ink-secondary)]">
                        {row.error || "—"}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </section>
      )}
    </div>
  );
}
