"use client";

import React, { useMemo, useState } from "react";
import { Plus, Trash2, UserCog } from "lucide-react";
import { useFestMembers } from "@/hooks/fests/use-fest-members";
import {
  useAddEventOrganiser,
  useEventOrganisers,
  useRemoveEventOrganiser,
} from "@/hooks/events/use-event-management";
import { useToast } from "@/providers/toast-provider";
import { apiErrorMessage } from "@/lib/utils";
import { Alert } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { EmptyState } from "@/components/ui/empty-state";
import { Select } from "@/components/ui/select";
import { Skeleton } from "@/components/ui/skeleton";

function getInitials(name?: string | null, email?: string): string {
  const src = (name || email || "?").trim();
  const parts = src.split(/\s+/).filter(Boolean);
  if (parts.length >= 2) {
    return `${parts[0][0]}${parts[1][0]}`.toUpperCase();
  }
  return src.slice(0, 2).toUpperCase();
}

export function EventOrganisersTab({
  festSlug,
  eventSlug,
  canManage,
  canReadMembers,
}: {
  festSlug: string;
  eventSlug: string;
  canManage: boolean;
  canReadMembers: boolean;
}) {
  const toast = useToast();
  const {
    data: organisers = [],
    isLoading,
    isError,
    error,
    refetch,
  } = useEventOrganisers(festSlug, eventSlug);

  const { data: festMembers = [] } = useFestMembers(festSlug, {
    enabled: canManage && canReadMembers,
  });

  const addOrganiser = useAddEventOrganiser(festSlug, eventSlug);
  const removeOrganiser = useRemoveEventOrganiser(festSlug, eventSlug);

  const [selectedMemberId, setSelectedMemberId] = useState("");
  const [removingId, setRemovingId] = useState<string | null>(null);
  const [actionError, setActionError] = useState<string | null>(null);

  const existingIds = useMemo(
    () => new Set(organisers.map((o) => o.member_id)),
    [organisers]
  );

  const availableMemberOptions = useMemo(
    () =>
      festMembers
        .filter((m) => !existingIds.has(m.id))
        .map((m) => ({
          value: m.id,
          label: m.name ? `${m.name} (${m.email})` : m.email,
        })),
    [festMembers, existingIds]
  );

  const handleAdd = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!selectedMemberId) return;
    setActionError(null);
    try {
      const added = await addOrganiser.mutateAsync(selectedMemberId);
      setSelectedMemberId("");
      toast.success(
        `Added ${added.name || added.email} as an organiser.`,
        "Organiser added"
      );
    } catch (err) {
      setActionError(apiErrorMessage(err, "Failed to add organiser."));
    }
  };

  const handleRemove = async (memberId: string, label: string) => {
    setActionError(null);
    setRemovingId(memberId);
    try {
      await removeOrganiser.mutateAsync(memberId);
      toast.info(`Removed ${label} from event organisers.`);
    } catch (err) {
      setActionError(apiErrorMessage(err, "Failed to remove organiser."));
    } finally {
      setRemovingId(null);
    }
  };

  return (
    <div className="space-y-5 font-sans">
      {canManage && (
        <form
          onSubmit={handleAdd}
          className="rounded-[16px] border border-[var(--card-line)] bg-[var(--card-solid)] p-5 space-y-3"
        >
          <div>
            <h2 className="text-sm font-semibold text-[var(--ink-primary)]">
              Add event organiser
            </h2>
            <p className="text-xs text-[var(--ink-secondary)] mt-0.5">
              Event organisers can manage this event&apos;s timeline, tasks, and
              operations.
            </p>
          </div>

          {actionError && (
            <Alert variant="error" title="Action failed">
              {actionError}
            </Alert>
          )}

          {!canReadMembers ? (
            <p className="text-xs text-[var(--ink-tertiary)]">
              You need permission to view fest members in order to assign
              organisers.
            </p>
          ) : (
            <div className="flex flex-col sm:flex-row sm:items-end gap-2.5">
              <div className="flex-1 max-w-md">
                <Select
                  label="Fest member"
                  value={selectedMemberId}
                  onChange={(e) => {
                    setSelectedMemberId(e.target.value);
                    if (actionError) setActionError(null);
                  }}
                  options={availableMemberOptions}
                  placeholder={
                    availableMemberOptions.length === 0
                      ? "All fest members are already assigned"
                      : "Select a member..."
                  }
                  disabled={
                    addOrganiser.isPending || availableMemberOptions.length === 0
                  }
                  className="h-9 text-xs"
                />
              </div>
              <Button
                type="submit"
                variant="primary"
                size="sm"
                disabled={!selectedMemberId}
                isLoading={addOrganiser.isPending}
                className="h-9 px-4 text-xs gap-1.5 shrink-0"
              >
                <Plus className="h-3.5 w-3.5" />
                <span>Add organiser</span>
              </Button>
            </div>
          )}
        </form>
      )}

      {isError && (
        <Alert variant="error" title="Could not load organisers">
          <div className="flex flex-col sm:flex-row sm:items-center justify-between gap-2">
            <span>
              {apiErrorMessage(error, "Failed to load event organisers.")}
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

      <section className="rounded-[16px] border border-[var(--card-line)] bg-[var(--card-solid)] p-5 space-y-4">
        <div className="flex items-center justify-between">
          <h2 className="text-sm font-semibold text-[var(--ink-primary)] flex items-center gap-2">
            <UserCog className="h-4 w-4 text-[var(--ink-secondary)]" />
            <span>Assigned organisers ({organisers.length})</span>
          </h2>
        </div>

        {isLoading ? (
          <div className="space-y-2.5">
            {Array.from({ length: 3 }).map((_, i) => (
              <div
                key={i}
                className="flex items-center justify-between rounded-[12px] border border-[var(--card-line)] p-3"
              >
                <div className="flex items-center gap-3">
                  <Skeleton className="h-9 w-9 rounded-[8px]" />
                  <div className="space-y-1.5">
                    <Skeleton className="h-3.5 w-32" />
                    <Skeleton className="h-3 w-44" />
                  </div>
                </div>
                <Skeleton className="h-8 w-8 rounded-[8px]" />
              </div>
            ))}
          </div>
        ) : organisers.length === 0 ? (
          <EmptyState
            title="No event organisers yet"
            description="Assign fest members above to give them event-level access to manage timeline and tasks."
          />
        ) : (
          <div className="divide-y divide-[var(--card-line)] rounded-[12px] border border-[var(--card-line)]">
            {organisers.map((org) => {
              const display = org.name || org.email;
              return (
                <div
                  key={org.member_id}
                  className="flex items-center justify-between gap-3 px-4 py-3"
                >
                  <div className="flex items-center gap-3 min-w-0">
                    <div className="flex h-9 w-9 shrink-0 items-center justify-center rounded-[8px] border border-[var(--card-line)] bg-[var(--card-solid-subtle)] text-xs font-semibold text-[var(--ink-primary)]">
                      {getInitials(org.name, org.email)}
                    </div>
                    <div className="min-w-0">
                      <p className="text-sm font-medium text-[var(--ink-primary)] truncate">
                        {display}
                      </p>
                      <p className="text-xs text-[var(--ink-secondary)] truncate">
                        {org.email}
                      </p>
                    </div>
                  </div>

                  {canManage && (
                    <Button
                      type="button"
                      variant="ghost"
                      size="icon"
                      aria-label={`Remove ${display}`}
                      disabled={removingId === org.member_id}
                      isLoading={removingId === org.member_id}
                      onClick={() => void handleRemove(org.member_id, display)}
                      className="h-8 w-8 text-[var(--ink-tertiary)] hover:text-[var(--color-coral)] hover:bg-[var(--color-coral-dim)] shrink-0"
                    >
                      <Trash2 className="h-3.5 w-3.5" />
                    </Button>
                  )}
                </div>
              );
            })}
          </div>
        )}
      </section>
    </div>
  );
}
