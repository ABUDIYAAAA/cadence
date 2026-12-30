"use client";

import React, { useEffect, useMemo, useState } from "react";
import { useRouter } from "next/navigation";
import { ChevronLeft, ChevronRight, Eye, RefreshCw, X } from "lucide-react";
import { useFestWorkspace } from "@/providers/fest-workspace-provider";
import { useFestAuditLogs } from "@/hooks/fests/use-fest-audit";
import { apiErrorMessage } from "@/lib/utils";
import type { AuditLogFilter, AuditLogResponse } from "@/types/fests";
import { ActionMenu } from "@/components/ui/action-menu";
import { Alert } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Dialog } from "@/components/ui/dialog";
import { EmptyState } from "@/components/ui/empty-state";
import { Input } from "@/components/ui/input";
import { Select } from "@/components/ui/select";
import { AdminTablePageSkeleton, Skeleton } from "@/components/ui/skeleton";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";

const PAGE_SIZE = 25;

function AuditTableSkeleton() {
  return (
    <div className="w-full overflow-x-auto font-sans">
      <Table>
        <TableHeader>
          <TableRow>
            <TableHead>Time</TableHead>
            <TableHead>Action</TableHead>
            <TableHead>Actor</TableHead>
            <TableHead className="hidden md:table-cell">Target</TableHead>
            <TableHead>Description</TableHead>
            <TableHead className="text-right">Details</TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {Array.from({ length: 6 }).map((_, i) => (
            <TableRow key={i}>
              <TableCell>
                <Skeleton className="h-3.5 w-28" />
              </TableCell>
              <TableCell>
                <Skeleton className="h-5 w-28 rounded-full" />
              </TableCell>
              <TableCell>
                <Skeleton className="h-3.5 w-36" />
              </TableCell>
              <TableCell className="hidden md:table-cell">
                <Skeleton className="h-3.5 w-24" />
              </TableCell>
              <TableCell>
                <Skeleton className="h-3.5 w-48" />
              </TableCell>
              <TableCell className="text-right">
                <Skeleton className="h-8 w-8 rounded-[8px] ml-auto" />
              </TableCell>
            </TableRow>
          ))}
        </TableBody>
      </Table>
    </div>
  );
}

function getActionBadgeVariant(
  action: string
): "emerald" | "coral" | "amber" | "blue" | "subtle" {
  const lower = action.toLowerCase();
  if (lower.includes("delete") || lower.includes("remove") || lower.includes("revoke")) {
    return "coral";
  }
  if (lower.includes("create") || lower.includes("add") || lower.includes("claim")) {
    return "emerald";
  }
  if (lower.includes("transfer")) {
    return "amber";
  }
  if (lower.includes("update") || lower.includes("upload")) {
    return "blue";
  }
  return "subtle";
}

function formatTimestamp(iso: string): string {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return iso;
  return d.toLocaleString([], {
    month: "short",
    day: "numeric",
    hour: "2-digit",
    minute: "2-digit",
    second: "2-digit",
  });
}

function toStartOfDayRFC3339(dateStr: string): string | undefined {
  if (!dateStr) return undefined;
  const d = new Date(`${dateStr}T00:00:00.000Z`);
  return Number.isNaN(d.getTime()) ? undefined : d.toISOString();
}

function toEndOfDayRFC3339(dateStr: string): string | undefined {
  if (!dateStr) return undefined;
  const d = new Date(`${dateStr}T23:59:59.999Z`);
  return Number.isNaN(d.getTime()) ? undefined : d.toISOString();
}

export default function AuditPageClient() {
  const router = useRouter();
  const {
    slug,
    fest,
    isLoading: workspaceLoading,
    canReadAuditLogs,
  } = useFestWorkspace();

  // Route guard: redirect members without fest.audit.read to workspace overview
  useEffect(() => {
    if (!workspaceLoading && fest && !canReadAuditLogs) {
      router.replace(`/fests/${encodeURIComponent(slug)}`);
    }
  }, [workspaceLoading, fest, canReadAuditLogs, slug, router]);

  const [actionFilter, setActionFilter] = useState("");
  const [targetTypeFilter, setTargetTypeFilter] = useState("");
  const [fromDate, setFromDate] = useState("");
  const [toDate, setToDate] = useState("");
  const [page, setPage] = useState(0);
  const [selectedLog, setSelectedLog] = useState<AuditLogResponse | null>(null);

  const filter = useMemo<AuditLogFilter>(
    () => ({
      action: actionFilter.trim() || undefined,
      target_type: targetTypeFilter || undefined,
      from: toStartOfDayRFC3339(fromDate),
      to: toEndOfDayRFC3339(toDate),
      limit: PAGE_SIZE,
      offset: page * PAGE_SIZE,
    }),
    [actionFilter, targetTypeFilter, fromDate, toDate, page]
  );

  const {
    data,
    isLoading: logsLoading,
    isFetching,
    isError,
    error,
    refetch,
  } = useFestAuditLogs(slug, filter, {
    enabled: Boolean(fest) && canReadAuditLogs,
  });

  if (workspaceLoading || !fest || !canReadAuditLogs) {
    return <AdminTablePageSkeleton />;
  }

  const logs = data?.logs ?? [];
  const total = data?.total ?? 0;
  const totalPages = Math.max(1, Math.ceil(total / PAGE_SIZE));
  const startIdx = total === 0 ? 0 : page * PAGE_SIZE + 1;
  const endIdx = Math.min(total, (page + 1) * PAGE_SIZE);

  const hasFilters = Boolean(
    actionFilter.trim() || targetTypeFilter || fromDate || toDate
  );

  const resetFilters = () => {
    setActionFilter("");
    setTargetTypeFilter("");
    setFromDate("");
    setToDate("");
    setPage(0);
  };

  return (
    <div className="space-y-6 font-sans">
      {/* Header */}
      <header className="flex flex-col md:flex-row md:items-center justify-between gap-4">
        <div>
          <h1 className="text-xl sm:text-2xl font-bold tracking-tight text-[var(--ink-primary)]">
            Audit Logs
          </h1>
          <p className="text-sm text-[var(--ink-secondary)] mt-1">
            Review recorded actions and permission changes across {fest.name}.
          </p>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <Button
            variant="outline"
            size="sm"
            onClick={() => refetch()}
            disabled={isFetching}
            className="h-9 px-3 text-xs gap-1.5"
            title="Refresh audit logs"
          >
            <RefreshCw
              className={`h-3.5 w-3.5 ${isFetching ? "animate-spin" : ""}`}
            />
            <span className="hidden sm:inline">Refresh</span>
          </Button>
        </div>
      </header>

      {/* Error State */}
      {isError && (
        <Alert variant="error" title="Could not load audit logs">
          <div className="flex flex-col sm:flex-row sm:items-center justify-between gap-2">
            <span>
              {apiErrorMessage(error, "Failed to fetch audit logs.")}
            </span>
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

      {/* Primary Surface: Filters + Audit Table + Pagination */}
      <div className="bg-[var(--card-solid)] border border-[var(--card-line)] rounded-[16px] p-4 sm:p-5 space-y-4">
        {/* Filters */}
        <div className="flex flex-wrap items-end gap-2.5">
          <div className="w-full sm:w-52">
            <Input
              label="Action"
              placeholder="e.g. fest.member.added"
              value={actionFilter}
              onChange={(e) => {
                setActionFilter(e.target.value);
                setPage(0);
              }}
              className="h-9 text-xs font-mono"
            />
          </div>

          <div className="w-full sm:w-40">
            <Select
              label="Target"
              value={targetTypeFilter}
              onChange={(e) => {
                setTargetTypeFilter(e.target.value);
                setPage(0);
              }}
              className="h-9 text-xs"
              options={[
                { value: "", label: "All targets" },
                { value: "fest", label: "Fest" },
                { value: "fest_member", label: "Member" },
                { value: "fest_role", label: "Role" },
                { value: "fest_logo", label: "Logo" },
              ]}
            />
          </div>

          <div className="w-[calc(50%-0.35rem)] sm:w-36">
            <Input
              label="From"
              type="date"
              value={fromDate}
              onChange={(e) => {
                setFromDate(e.target.value);
                setPage(0);
              }}
              className="h-9 text-xs"
            />
          </div>

          <div className="w-[calc(50%-0.35rem)] sm:w-36">
            <Input
              label="To"
              type="date"
              value={toDate}
              min={fromDate || undefined}
              onChange={(e) => {
                setToDate(e.target.value);
                setPage(0);
              }}
              className="h-9 text-xs"
            />
          </div>

          {hasFilters && (
            <Button
              variant="ghost"
              size="sm"
              onClick={resetFilters}
              className="h-9 px-2.5 text-xs text-[var(--ink-secondary)] gap-1"
            >
              <X className="h-3.5 w-3.5" />
              <span>Reset</span>
            </Button>
          )}
        </div>

        {/* Table */}
        {logsLoading && logs.length === 0 ? (
          <AuditTableSkeleton />
        ) : logs.length === 0 ? (
          <EmptyState
            title={hasFilters ? "No matching audit logs" : "No audit logs yet"}
            description={
              hasFilters
                ? "Try adjusting or clearing your filter criteria."
                : "Activity in this fest will appear here automatically."
            }
            action={
              hasFilters ? (
                <Button variant="outline" size="sm" onClick={resetFilters}>
                  Clear filters
                </Button>
              ) : undefined
            }
          />
        ) : (
          <>
            <div className="w-full overflow-x-auto">
              <Table>
                <TableHeader>
                  <TableRow>
                    <TableHead>Time</TableHead>
                    <TableHead>Action</TableHead>
                    <TableHead>Actor</TableHead>
                    <TableHead className="hidden md:table-cell">
                      Target
                    </TableHead>
                    <TableHead>Description</TableHead>
                    <TableHead className="text-right">Actions</TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {logs.map((entry) => (
                    <TableRow
                      key={entry.id}
                      onClick={() => setSelectedLog(entry)}
                      className="cursor-pointer"
                    >
                      <TableCell className="text-xs tabular-nums text-[var(--ink-secondary)] whitespace-nowrap">
                        {formatTimestamp(entry.created_at)}
                      </TableCell>
                      <TableCell className="whitespace-nowrap">
                        <Badge
                          variant={getActionBadgeVariant(entry.action)}
                          size="sm"
                          className="font-mono"
                        >
                          {entry.action}
                        </Badge>
                      </TableCell>
                      <TableCell className="text-xs text-[var(--ink-primary)] whitespace-nowrap">
                        {entry.actor_email || (
                          <span className="text-[var(--ink-tertiary)]">
                            System
                          </span>
                        )}
                      </TableCell>
                      <TableCell className="hidden md:table-cell text-xs text-[var(--ink-secondary)] whitespace-nowrap">
                        <span className="font-mono">{entry.target_type}</span>
                      </TableCell>
                      <TableCell className="text-xs text-[var(--ink-primary)] max-w-xs truncate">
                        {entry.description}
                      </TableCell>
                      <TableCell
                        className="text-right whitespace-nowrap"
                        onClick={(e) => e.stopPropagation()}
                      >
                        <ActionMenu
                          label="Audit log actions"
                          items={[
                            {
                              label: "View details",
                              icon: Eye,
                              onClick: () => setSelectedLog(entry),
                            },
                          ]}
                        />
                      </TableCell>
                    </TableRow>
                  ))}
                </TableBody>
              </Table>
            </div>

            {/* Pagination Footer */}
            <div className="flex flex-col sm:flex-row sm:items-center justify-between gap-2 pt-1 text-xs text-[var(--ink-secondary)]">
              <span className="tabular-nums">
                Showing {startIdx}–{endIdx} of {total}
              </span>
              <div className="flex items-center gap-1.5">
                <Button
                  variant="outline"
                  size="sm"
                  disabled={page === 0 || isFetching}
                  onClick={() => setPage((p) => Math.max(0, p - 1))}
                  className="h-8 px-2.5 text-xs gap-1"
                >
                  <ChevronLeft className="h-3.5 w-3.5" />
                  <span>Prev</span>
                </Button>
                <span className="px-2 tabular-nums">
                  Page {page + 1} / {totalPages}
                </span>
                <Button
                  variant="outline"
                  size="sm"
                  disabled={page + 1 >= totalPages || isFetching}
                  onClick={() => setPage((p) => p + 1)}
                  className="h-8 px-2.5 text-xs gap-1"
                >
                  <span>Next</span>
                  <ChevronRight className="h-3.5 w-3.5" />
                </Button>
              </div>
            </div>
          </>
        )}
      </div>

      {/* Audit Log Detail Modal */}
      <Dialog
        open={Boolean(selectedLog)}
        onClose={() => setSelectedLog(null)}
        title="Audit Event Details"
        description={
          selectedLog ? formatTimestamp(selectedLog.created_at) : undefined
        }
        className="max-w-xl"
        footer={
          <Button
            variant="outline"
            size="sm"
            onClick={() => setSelectedLog(null)}
          >
            Close
          </Button>
        }
      >
        {selectedLog && (
          <div className="space-y-3 font-sans text-xs">
            <div className="flex flex-wrap items-center gap-2">
              <Badge
                variant={getActionBadgeVariant(selectedLog.action)}
                size="sm"
                className="font-mono"
              >
                {selectedLog.action}
              </Badge>
              <Badge variant="subtle" size="sm" className="font-mono">
                {selectedLog.target_type}
              </Badge>
            </div>

            <p className="text-sm font-medium text-[var(--ink-primary)]">
              {selectedLog.description}
            </p>

            <dl className="grid grid-cols-1 sm:grid-cols-2 gap-2.5 rounded-[12px] border border-[var(--card-line)] bg-[var(--card-solid-subtle)] p-3">
              <div>
                <dt className="text-[11px] text-[var(--ink-tertiary)]">Actor</dt>
                <dd className="text-xs font-medium text-[var(--ink-primary)] break-all">
                  {selectedLog.actor_email || "System"}
                </dd>
              </div>
              {selectedLog.target_id && (
                <div>
                  <dt className="text-[11px] text-[var(--ink-tertiary)]">
                    Target ID
                  </dt>
                  <dd className="font-mono text-[11px] text-[var(--ink-primary)] break-all">
                    {selectedLog.target_id}
                  </dd>
                </div>
              )}
              {selectedLog.ip_address && (
                <div>
                  <dt className="text-[11px] text-[var(--ink-tertiary)]">
                    IP Address
                  </dt>
                  <dd className="font-mono text-[11px] text-[var(--ink-primary)]">
                    {selectedLog.ip_address}
                  </dd>
                </div>
              )}
              {selectedLog.device_id && (
                <div>
                  <dt className="text-[11px] text-[var(--ink-tertiary)]">
                    Device ID
                  </dt>
                  <dd className="font-mono text-[11px] text-[var(--ink-primary)] break-all">
                    {selectedLog.device_id}
                  </dd>
                </div>
              )}
              {selectedLog.user_agent && (
                <div className="sm:col-span-2">
                  <dt className="text-[11px] text-[var(--ink-tertiary)]">
                    User Agent
                  </dt>
                  <dd className="text-[11px] text-[var(--ink-secondary)] break-all">
                    {selectedLog.user_agent}
                  </dd>
                </div>
              )}
            </dl>

            {selectedLog.metadata &&
              Object.keys(selectedLog.metadata).length > 0 && (
                <div className="space-y-1.5">
                  <span className="block text-[11px] font-semibold uppercase tracking-wider text-[var(--ink-tertiary)]">
                    Metadata
                  </span>
                  <pre className="rounded-[12px] border border-[var(--card-line)] bg-[var(--card-solid-subtle)] p-3 font-mono text-[11px] text-[var(--ink-primary)] overflow-x-auto max-h-56">
                    {JSON.stringify(selectedLog.metadata, null, 2)}
                  </pre>
                </div>
              )}
          </div>
        )}
      </Dialog>
    </div>
  );
}
