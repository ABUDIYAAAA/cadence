"use client";

import React, { useEffect, useMemo, useRef, useState } from "react";
import Link from "next/link";
import { useRouter } from "next/navigation";
import {
  ArrowLeft,
  Check,
  CheckSquare,
  Clock,
  Handshake,
  ImagePlus,
  Settings,
  ShieldCheck,
  Trash2,
  Trophy,
  Upload,
  UserCog,
  Users,
} from "lucide-react";
import { useFestWorkspace } from "@/providers/fest-workspace-provider";
import { useToast } from "@/providers/toast-provider";
import {
  useDeleteEvent,
  useFestEvent,
  useUpdateEvent,
  useUploadEventBanner,
} from "@/hooks/events/use-events";
import { useFestSponsors } from "@/hooks/fests/use-sponsors";
import { resolveMediaUrl } from "@/lib/api-client";
import { apiErrorMessage } from "@/lib/utils";
import type {
  EventResponse,
  EventStatus,
  EventVisibility,
  ParticipationMode,
  WaitlistPromotionMode,
} from "@/types/events";
import { Alert } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Dialog } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Select } from "@/components/ui/select";
import { AdminTablePageSkeleton } from "@/components/ui/skeleton";
import { Textarea } from "@/components/ui/textarea";
import { EventOrganisersTab } from "@/components/events/event-organisers-tab";
import { EventTimelineTab } from "@/components/events/event-timeline-tab";
import { EventTasksTab } from "@/components/events/event-tasks-tab";
import { EventUsersTab } from "@/components/events/event-users-tab";
import { EventTeamsApprovalTab } from "@/components/events/event-teams-approval-tab";

type EventTab =
  | "details"
  | "users"
  | "organisers"
  | "timeline"
  | "tasks"
  | "team-approvals";

const STATUS_OPTIONS = [
  { value: "draft", label: "Draft" },
  { value: "published", label: "Published" },
  { value: "archived", label: "Archived" },
];

const VISIBILITY_OPTIONS = [
  { value: "public", label: "Public" },
  { value: "restricted", label: "Restricted" },
];

const PARTICIPATION_OPTIONS = [
  { value: "solo", label: "Solo" },
  { value: "team", label: "Team" },
];

const WAITLIST_MODE_OPTIONS = [
  { value: "manual", label: "Manual approval" },
  { value: "auto_fifo", label: "Auto-promote (FIFO)" },
];

const MAX_BANNER_BYTES = 10 * 1024 * 1024;
const ALLOWED_BANNER_TYPES = new Set(["image/jpeg", "image/png", "image/webp"]);

function toLocalDateTime(iso?: string | null): string {
  if (!iso) return "";
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return "";
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

function toISOOrNull(localValue: string): string | null {
  if (!localValue.trim()) return null;
  const d = new Date(localValue);
  return Number.isNaN(d.getTime()) ? null : d.toISOString();
}

function renderStatusBadge(status: EventStatus) {
  switch (status) {
    case "published":
      return (
        <Badge variant="emerald" dot size="sm" className="capitalize">
          {status}
        </Badge>
      );
    case "archived":
      return (
        <Badge variant="subtle" size="sm" className="capitalize">
          {status}
        </Badge>
      );
    default:
      return (
        <Badge variant="amber" size="sm" className="capitalize">
          {status}
        </Badge>
      );
  }
}

interface EventFormState {
  name: string;
  slug: string;
  status: EventStatus;
  visibility: EventVisibility;
  venue: string;
  description: string;
  startTime: string;
  endTime: string;
  regStart: string;
  regEnd: string;
  maxCapacity: string;
  waitlistEnabled: boolean;
  waitlistMode: WaitlistPromotionMode;
  allowReregister: boolean;
  participationMode: ParticipationMode;
  canFormTeams: boolean;
  minTeamSize: string;
  maxTeamSize: string;
  teamsRequireApproval: boolean;
  allowMultipleTeams: boolean;
  disbandTeamOnCancel: boolean;
  firstPrize: string;
  secondPrize: string;
  thirdPrize: string;
  timelinePublic: boolean;
  sponsorIds: string[];
}

function eventToForm(ev: EventResponse): EventFormState {
  return {
    name: ev.name,
    slug: ev.slug,
    status: ev.status,
    visibility: ev.visibility,
    venue: ev.venue ?? "",
    description: ev.description ?? "",
    startTime: toLocalDateTime(ev.start_time),
    endTime: toLocalDateTime(ev.end_time),
    regStart: toLocalDateTime(ev.reg_start),
    regEnd: toLocalDateTime(ev.reg_end),
    maxCapacity: ev.max_capacity != null ? String(ev.max_capacity) : "",
    waitlistEnabled: ev.waitlist_enabled,
    waitlistMode: ev.preferences?.waitlist_promotion_mode ?? "manual",
    allowReregister: ev.preferences?.allow_reregister ?? true,
    participationMode: ev.participation_mode,
    canFormTeams: ev.can_form_teams,
    minTeamSize: String(ev.min_team_size ?? 1),
    maxTeamSize: String(ev.max_team_size ?? 4),
    teamsRequireApproval: ev.teams_require_approval,
    allowMultipleTeams: ev.allow_multiple_teams,
    disbandTeamOnCancel: ev.preferences?.disband_team_on_cancel ?? false,
    firstPrize: ev.first_prize ?? "",
    secondPrize: ev.second_prize ?? "",
    thirdPrize: ev.third_prize ?? "",
    timelinePublic: ev.timeline_public,
    sponsorIds: (ev.sponsors ?? []).map((s) => s.id),
  };
}

function EventDetailEditor({
  festSlug,
  event,
  canEdit,
  canDelete,
  canReadMembers,
  canReadSponsors,
}: {
  festSlug: string;
  event: EventResponse;
  canEdit: boolean;
  canDelete: boolean;
  canReadMembers: boolean;
  canReadSponsors: boolean;
}) {
  const router = useRouter();
  const toast = useToast();
  const eventsHref = `/fests/${encodeURIComponent(festSlug)}/events`;

  const updateEvent = useUpdateEvent(festSlug, event.slug);
  const deleteEvent = useDeleteEvent(festSlug);
  const uploadBanner = useUploadEventBanner(festSlug, event.slug);
  const { data: festSponsors = [] } = useFestSponsors(festSlug, {
    enabled: canReadSponsors,
  });

  const initialForm = useMemo(() => eventToForm(event), [event]);
  const [activeTab, setActiveTab] = useState<EventTab>("details");
  const [form, setForm] = useState<EventFormState>(initialForm);
  const [saveError, setSaveError] = useState<string | null>(null);
  const [bannerError, setBannerError] = useState<string | null>(null);
  const [deleteOpen, setDeleteOpen] = useState(false);
  const [deleteConfirmName, setDeleteConfirmName] = useState("");
  const fileInputRef = useRef<HTMLInputElement>(null);

  const isDirty = useMemo(
    () => JSON.stringify(form) !== JSON.stringify(initialForm),
    [form, initialForm]
  );

  const setField = <K extends keyof EventFormState>(
    key: K,
    value: EventFormState[K]
  ) => {
    setForm((prev) => ({ ...prev, [key]: value }));
    if (saveError) setSaveError(null);
  };

  const handleDiscard = () => {
    setForm(initialForm);
    setSaveError(null);
  };

  const handleBannerChange = async (e: React.ChangeEvent<HTMLInputElement>) => {
    setBannerError(null);
    const file = e.target.files?.[0];
    e.target.value = "";
    if (!file) return;

    if (!ALLOWED_BANNER_TYPES.has(file.type)) {
      setBannerError("Banner must be a JPEG, PNG, or WebP image.");
      return;
    }
    if (file.size > MAX_BANNER_BYTES) {
      setBannerError("Banner exceeds maximum size of 10 MB.");
      return;
    }

    try {
      await uploadBanner.mutateAsync(file);
      toast.success("Banner upload queued for processing.", "Banner updated");
    } catch (err) {
      setBannerError(apiErrorMessage(err, "Failed to upload banner."));
    }
  };

  const handleSave = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!canEdit) return;
    setSaveError(null);

    const startISO = toISOOrNull(form.startTime);
    const endISO = toISOOrNull(form.endTime);
    if (!form.name.trim() || form.name.trim().length < 2) {
      setSaveError("Event name must be at least 2 characters.");
      return;
    }
    if (!startISO || !endISO) {
      setSaveError("Valid start and end date & time are required.");
      return;
    }
    if (new Date(endISO) < new Date(startISO)) {
      setSaveError("End date & time must be on or after the start date & time.");
      return;
    }

    const maxCap = form.maxCapacity.trim()
      ? Number(form.maxCapacity.trim())
      : null;
    if (maxCap !== null && (!Number.isInteger(maxCap) || maxCap < 1)) {
      setSaveError("Max capacity must be a positive whole number.");
      return;
    }

    const minSize = Number(form.minTeamSize) || 1;
    const maxSize = Number(form.maxTeamSize) || minSize;
    if (form.participationMode === "team" && (minSize < 1 || maxSize < minSize)) {
      setSaveError("Max team size must be greater than or equal to min team size.");
      return;
    }

    try {
      const updated = await updateEvent.mutateAsync({
        name: form.name.trim(),
        slug: form.slug.trim() || undefined,
        status: form.status,
        visibility: form.visibility,
        venue: form.venue.trim(),
        description: form.description,
        start_time: startISO,
        end_time: endISO,
        reg_start: toISOOrNull(form.regStart),
        reg_end: toISOOrNull(form.regEnd),
        max_capacity: maxCap,
        waitlist_enabled: form.waitlistEnabled,
        participation_mode: form.participationMode,
        can_form_teams:
          form.participationMode === "team" ? form.canFormTeams : false,
        min_team_size: form.participationMode === "team" ? minSize : 1,
        max_team_size: form.participationMode === "team" ? maxSize : 1,
        teams_require_approval: form.teamsRequireApproval,
        allow_multiple_teams: form.allowMultipleTeams,
        first_prize: form.firstPrize.trim() || null,
        second_prize: form.secondPrize.trim() || null,
        third_prize: form.thirdPrize.trim() || null,
        timeline_public: form.timelinePublic,
        sponsor_ids: form.sponsorIds,
        preferences: {
          waitlist_promotion_mode: form.waitlistMode,
          allow_reregister: form.allowReregister,
          disband_team_on_cancel: form.disbandTeamOnCancel,
        },
      });
      toast.success(`Saved changes to "${updated.name}".`, "Event updated");
      if (updated.slug !== event.slug) {
        router.replace(
          `/fests/${encodeURIComponent(festSlug)}/events/${encodeURIComponent(updated.slug)}`
        );
      }
    } catch (err) {
      setSaveError(apiErrorMessage(err, "Failed to save event changes."));
    }
  };

  const handleConfirmDelete = async () => {
    if (deleteConfirmName.trim() !== event.name) return;
    try {
      await deleteEvent.mutateAsync(event.slug);
      toast.info(`Event "${event.name}" deleted.`, "Event deleted");
      router.replace(eventsHref);
    } catch (err) {
      toast.error(apiErrorMessage(err, "Failed to delete event."), "Error");
    }
  };

  const bannerSrc = resolveMediaUrl(event.banner_url);
  const disabled = !canEdit || updateEvent.isPending;

  const tabs: Array<{
    key: EventTab;
    label: string;
    icon: React.ComponentType<{ className?: string }>;
  }> = [
    { key: "details", label: "Details", icon: Settings },
    { key: "users", label: "Users", icon: Users },
    { key: "organisers", label: "Organisers", icon: UserCog },
    { key: "timeline", label: "Timeline", icon: Clock },
    { key: "tasks", label: "Tasks", icon: CheckSquare },
    ...(event.participation_mode === "team"
      ? [
          {
            key: "team-approvals" as const,
            label: "Team Approvals",
            icon: ShieldCheck,
          },
        ]
      : []),
  ];

  return (
    <div className="space-y-6 pb-20 font-sans">
      {/* Header */}
      <header className="flex flex-col sm:flex-row sm:items-center justify-between gap-4">
        <div className="space-y-1.5 min-w-0">
          <Link
            href={eventsHref}
            className="inline-flex items-center gap-1.5 text-xs font-medium text-[var(--ink-secondary)] hover:text-[var(--ink-primary)] transition-colors"
          >
            <ArrowLeft className="h-3.5 w-3.5" />
            <span>Back to events</span>
          </Link>
          <div className="flex flex-wrap items-center gap-2.5">
            <h1 className="text-xl sm:text-2xl font-bold tracking-tight text-[var(--ink-primary)] truncate">
              {event.name}
            </h1>
            {renderStatusBadge(form.status)}
          </div>
          <p className="text-xs font-mono text-[var(--ink-tertiary)]">
            {event.slug}
          </p>
        </div>

        {activeTab === "details" && canEdit && isDirty && (
          <div className="flex items-center gap-2 shrink-0">
            <Button
              type="button"
              variant="outline"
              size="sm"
              onClick={handleDiscard}
              disabled={updateEvent.isPending}
              className="h-9 px-3 text-xs"
            >
              Discard
            </Button>
            <Button
              type="submit"
              form="event-details-form"
              variant="primary"
              size="sm"
              isLoading={updateEvent.isPending}
              className="h-9 px-4 text-xs font-semibold"
            >
              Save changes
            </Button>
          </div>
        )}
      </header>

      {/* Tabs */}
      <nav
        aria-label="Event sections"
        className="flex items-center gap-1 overflow-x-auto border-b border-[var(--card-line)]"
      >
        {tabs.map((tab) => {
          const Icon = tab.icon;
          const active = activeTab === tab.key;
          return (
            <button
              key={tab.key}
              type="button"
              onClick={() => setActiveTab(tab.key)}
              className={`relative inline-flex items-center gap-1.5 whitespace-nowrap px-3.5 py-2.5 text-xs font-medium transition-colors cursor-pointer ${
                active
                  ? "text-[var(--ink-primary)]"
                  : "text-[var(--ink-secondary)] hover:text-[var(--ink-primary)]"
              }`}
            >
              <Icon className="h-3.5 w-3.5" />
              <span>{tab.label}</span>
              {active && (
                <span className="absolute inset-x-0 bottom-0 h-0.5 rounded-full bg-[var(--ink-primary)]" />
              )}
            </button>
          );
        })}
      </nav>

      {activeTab === "users" && (
        <EventUsersTab
          festSlug={festSlug}
          eventSlug={event.slug}
          visibility={event.visibility}
          canManage={canEdit}
        />
      )}

      {activeTab === "team-approvals" && event.participation_mode === "team" && (
        <EventTeamsApprovalTab
          festSlug={festSlug}
          eventSlug={event.slug}
          teamsRequireApproval={event.teams_require_approval}
          canManage={canEdit}
        />
      )}

      {activeTab === "organisers" && (
        <EventOrganisersTab
          festSlug={festSlug}
          eventSlug={event.slug}
          canManage={canEdit}
          canReadMembers={canReadMembers}
        />
      )}

      {activeTab === "timeline" && (
        <EventTimelineTab
          festSlug={festSlug}
          eventSlug={event.slug}
          eventStartTime={event.start_time}
          canManage={canEdit}
        />
      )}

      {activeTab === "tasks" && (
        <EventTasksTab
          festSlug={festSlug}
          eventId={event.id}
          canManage={canEdit}
          canReadMembers={canReadMembers}
        />
      )}

      {activeTab === "details" && (
      <form id="event-details-form" onSubmit={handleSave} className="space-y-6">

      {saveError && (
        <Alert variant="error" title="Could not save event">
          {saveError}
        </Alert>
      )}

      {/* Banner */}
      <section className="rounded-[16px] border border-[var(--card-line)] bg-[var(--card-solid)] overflow-hidden">
        {bannerSrc ? (
          <div className="relative h-52 sm:h-60 min-h-[180px] w-full bg-[var(--card-solid-subtle)]">
            {/* eslint-disable-next-line @next/next/no-img-element */}
            <img
              src={bannerSrc}
              alt={`${event.name} banner`}
              className="h-full w-full object-cover"
            />
          </div>
        ) : (
          <div className="flex min-h-[148px] flex-col items-center justify-center bg-[var(--card-solid-subtle)]/60 px-4 py-10 text-[var(--ink-tertiary)] gap-2">
            <ImagePlus className="h-6 w-6 shrink-0" />
            <span className="text-xs">No banner uploaded yet</span>
          </div>
        )}

        <div className="flex flex-wrap items-center justify-between gap-3 border-t border-[var(--card-line)] px-5 py-3">
          <div className="text-xs text-[var(--ink-secondary)]">
            <span>Recommended 16:9 · JPEG, PNG, or WebP (max 10 MB)</span>
            {event.banner_status === "processing" && (
              <span className="ml-2 text-[var(--color-amber)] font-medium">
                Processing…
              </span>
            )}
          </div>
          {canEdit && (
            <>
              <input
                ref={fileInputRef}
                type="file"
                accept="image/jpeg,image/png,image/webp"
                onChange={(e) => void handleBannerChange(e)}
                className="hidden"
              />
              <Button
                type="button"
                variant="outline"
                size="sm"
                onClick={() => fileInputRef.current?.click()}
                isLoading={uploadBanner.isPending}
                className="h-8 px-3 text-xs gap-1.5"
              >
                <Upload className="h-3.5 w-3.5" />
                <span>{bannerSrc ? "Replace banner" : "Upload banner"}</span>
              </Button>
            </>
          )}
        </div>
        {bannerError && (
          <div className="px-5 pb-3">
            <p className="text-xs text-[var(--color-coral)]">{bannerError}</p>
          </div>
        )}
      </section>

      {/* Basics */}
      <section className="rounded-[16px] border border-[var(--card-line)] bg-[var(--card-solid)] p-5 space-y-4">
        <h2 className="text-sm font-semibold text-[var(--ink-primary)]">
          Basics
        </h2>

        <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
          <Input
            label="Event name *"
            value={form.name}
            onChange={(e) => setField("name", e.target.value)}
            disabled={disabled}
            required
          />
          <Input
            label="URL slug"
            value={form.slug}
            onChange={(e) => setField("slug", e.target.value)}
            disabled={disabled}
            className="font-mono text-xs"
          />
        </div>

        <div className="grid grid-cols-1 sm:grid-cols-3 gap-4">
          <Select
            label="Status"
            value={form.status}
            onChange={(e) => setField("status", e.target.value as EventStatus)}
            options={STATUS_OPTIONS}
            disabled={disabled}
            className="h-9 text-xs"
          />
          <Select
            label="Visibility"
            value={form.visibility}
            onChange={(e) =>
              setField("visibility", e.target.value as EventVisibility)
            }
            options={VISIBILITY_OPTIONS}
            disabled={disabled}
            className="h-9 text-xs"
          />
          <Input
            label="Venue"
            placeholder="e.g. Main Auditorium"
            value={form.venue}
            onChange={(e) => setField("venue", e.target.value)}
            disabled={disabled}
          />
        </div>

        <Textarea
          label="Description"
          rows={4}
          placeholder="Tell participants what this event is about, rules, and what to expect..."
          value={form.description}
          onChange={(e) => setField("description", e.target.value)}
          disabled={disabled}
        />
      </section>

      {/* Schedule */}
      <section className="rounded-[16px] border border-[var(--card-line)] bg-[var(--card-solid)] p-5 space-y-4">
        <h2 className="text-sm font-semibold text-[var(--ink-primary)]">
          Schedule
        </h2>

        <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
          <Input
            label="Start date & time *"
            type="datetime-local"
            value={form.startTime}
            onChange={(e) => setField("startTime", e.target.value)}
            disabled={disabled}
            required
          />
          <Input
            label="End date & time *"
            type="datetime-local"
            value={form.endTime}
            onChange={(e) => setField("endTime", e.target.value)}
            disabled={disabled}
            required
          />
        </div>

        <label
          className={`flex items-start justify-between gap-3 rounded-[10px] border border-[var(--card-line)] bg-[var(--card-solid-subtle)]/50 px-3.5 py-3 ${
            disabled ? "opacity-75" : "cursor-pointer"
          }`}
        >
          <div>
            <p className="text-xs font-semibold text-[var(--ink-primary)]">
              Public timeline
            </p>
            <p className="text-[11px] text-[var(--ink-secondary)] mt-0.5">
              Allow participants to see this event&apos;s timeline schedule.
            </p>
          </div>
          <input
            type="checkbox"
            checked={form.timelinePublic}
            onChange={(e) => setField("timelinePublic", e.target.checked)}
            disabled={disabled}
            className="mt-0.5 h-4 w-4 shrink-0 rounded accent-[var(--color-blue)] cursor-pointer disabled:cursor-not-allowed"
          />
        </label>
      </section>

      {/* Registration & Capacity */}
      <section className="rounded-[16px] border border-[var(--card-line)] bg-[var(--card-solid)] p-5 space-y-4">
        <h2 className="text-sm font-semibold text-[var(--ink-primary)]">
          Registration &amp; Capacity
        </h2>

        <div className="grid grid-cols-1 sm:grid-cols-3 gap-4">
          <Input
            label="Registration opens"
            type="datetime-local"
            value={form.regStart}
            onChange={(e) => setField("regStart", e.target.value)}
            disabled={disabled}
          />
          <Input
            label="Registration closes"
            type="datetime-local"
            value={form.regEnd}
            onChange={(e) => setField("regEnd", e.target.value)}
            disabled={disabled}
          />
          <Input
            label="Max capacity"
            type="number"
            min={1}
            placeholder="Unlimited"
            value={form.maxCapacity}
            onChange={(e) => setField("maxCapacity", e.target.value)}
            disabled={disabled}
          />
        </div>

        <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
          <label
            className={`flex items-start justify-between gap-3 rounded-[10px] border border-[var(--card-line)] bg-[var(--card-solid-subtle)]/50 px-3.5 py-3 ${
              disabled ? "opacity-75" : "cursor-pointer"
            }`}
          >
            <div>
              <p className="text-xs font-semibold text-[var(--ink-primary)]">
                Enable waitlist
              </p>
              <p className="text-[11px] text-[var(--ink-secondary)] mt-0.5">
                Queue extra registrations after capacity is reached.
              </p>
            </div>
            <input
              type="checkbox"
              checked={form.waitlistEnabled}
              onChange={(e) => setField("waitlistEnabled", e.target.checked)}
              disabled={disabled}
              className="mt-0.5 h-4 w-4 shrink-0 rounded accent-[var(--color-blue)] cursor-pointer disabled:cursor-not-allowed"
            />
          </label>

          <label
            className={`flex items-start justify-between gap-3 rounded-[10px] border border-[var(--card-line)] bg-[var(--card-solid-subtle)]/50 px-3.5 py-3 ${
              disabled ? "opacity-75" : "cursor-pointer"
            }`}
          >
            <div>
              <p className="text-xs font-semibold text-[var(--ink-primary)]">
                Allow re-registration
              </p>
              <p className="text-[11px] text-[var(--ink-secondary)] mt-0.5">
                Let cancelled participants register again later.
              </p>
            </div>
            <input
              type="checkbox"
              checked={form.allowReregister}
              onChange={(e) => setField("allowReregister", e.target.checked)}
              disabled={disabled}
              className="mt-0.5 h-4 w-4 shrink-0 rounded accent-[var(--color-blue)] cursor-pointer disabled:cursor-not-allowed"
            />
          </label>
        </div>

        {form.waitlistEnabled && (
          <div className="max-w-xs">
            <Select
              label="Waitlist promotion mode"
              value={form.waitlistMode}
              onChange={(e) =>
                setField("waitlistMode", e.target.value as WaitlistPromotionMode)
              }
              options={WAITLIST_MODE_OPTIONS}
              disabled={disabled}
              className="h-9 text-xs"
            />
          </div>
        )}
      </section>

      {/* Participation & Teams */}
      <section className="rounded-[16px] border border-[var(--card-line)] bg-[var(--card-solid)] p-5 space-y-4">
        <h2 className="text-sm font-semibold text-[var(--ink-primary)]">
          Participation &amp; Teams
        </h2>

        <div className="grid grid-cols-1 sm:grid-cols-3 gap-4">
          <Select
            label="Mode"
            value={form.participationMode}
            onChange={(e) => {
              const mode = e.target.value as ParticipationMode;
              setForm((prev) => ({
                ...prev,
                participationMode: mode,
                canFormTeams: mode === "team" ? true : false,
              }));
              if (saveError) setSaveError(null);
            }}
            options={PARTICIPATION_OPTIONS}
            disabled={disabled}
            className="h-9 text-xs"
          />

          {form.participationMode === "team" && (
            <>
              <Input
                label="Min team size"
                type="number"
                min={1}
                value={form.minTeamSize}
                onChange={(e) => setField("minTeamSize", e.target.value)}
                disabled={disabled}
              />
              <Input
                label="Max team size"
                type="number"
                min={1}
                value={form.maxTeamSize}
                onChange={(e) => setField("maxTeamSize", e.target.value)}
                disabled={disabled}
              />
            </>
          )}
        </div>

        {form.participationMode === "team" && (
          <div className="grid grid-cols-1 sm:grid-cols-3 gap-3">
            <label
              className={`flex items-start justify-between gap-3 rounded-[10px] border border-[var(--card-line)] bg-[var(--card-solid-subtle)]/50 px-3.5 py-3 ${
                disabled ? "opacity-75" : "cursor-pointer"
              }`}
            >
              <div>
                <p className="text-xs font-semibold text-[var(--ink-primary)]">
                  Require approval
                </p>
                <p className="text-[11px] text-[var(--ink-secondary)] mt-0.5">
                  Organisers review teams before confirming.
                </p>
              </div>
              <input
                type="checkbox"
                checked={form.teamsRequireApproval}
                onChange={(e) =>
                  setField("teamsRequireApproval", e.target.checked)
                }
                disabled={disabled}
                className="mt-0.5 h-4 w-4 shrink-0 rounded accent-[var(--color-blue)] cursor-pointer disabled:cursor-not-allowed"
              />
            </label>

            <label
              className={`flex items-start justify-between gap-3 rounded-[10px] border border-[var(--card-line)] bg-[var(--card-solid-subtle)]/50 px-3.5 py-3 ${
                disabled ? "opacity-75" : "cursor-pointer"
              }`}
            >
              <div>
                <p className="text-xs font-semibold text-[var(--ink-primary)]">
                  Allow multiple teams
                </p>
                <p className="text-[11px] text-[var(--ink-secondary)] mt-0.5">
                  Participants can join more than one team.
                </p>
              </div>
              <input
                type="checkbox"
                checked={form.allowMultipleTeams}
                onChange={(e) =>
                  setField("allowMultipleTeams", e.target.checked)
                }
                disabled={disabled}
                className="mt-0.5 h-4 w-4 shrink-0 rounded accent-[var(--color-blue)] cursor-pointer disabled:cursor-not-allowed"
              />
            </label>

            <label
              className={`flex items-start justify-between gap-3 rounded-[10px] border border-[var(--card-line)] bg-[var(--card-solid-subtle)]/50 px-3.5 py-3 ${
                disabled ? "opacity-75" : "cursor-pointer"
              }`}
            >
              <div>
                <p className="text-xs font-semibold text-[var(--ink-primary)]">
                  Disband on cancel
                </p>
                <p className="text-[11px] text-[var(--ink-secondary)] mt-0.5">
                  Disband the team when its registration is cancelled.
                </p>
              </div>
              <input
                type="checkbox"
                checked={form.disbandTeamOnCancel}
                onChange={(e) =>
                  setField("disbandTeamOnCancel", e.target.checked)
                }
                disabled={disabled}
                className="mt-0.5 h-4 w-4 shrink-0 rounded accent-[var(--color-blue)] cursor-pointer disabled:cursor-not-allowed"
              />
            </label>
          </div>
        )}
      </section>

      {/* Prizes */}
      <section className="rounded-[16px] border border-[var(--card-line)] bg-[var(--card-solid)] p-5 space-y-4">
        <h2 className="text-sm font-semibold text-[var(--ink-primary)] flex items-center gap-2">
          <Trophy className="h-4 w-4 text-[var(--ink-secondary)]" />
          <span>Prizes</span>
        </h2>

        <div className="grid grid-cols-1 sm:grid-cols-3 gap-4">
          <Input
            label="1st prize"
            placeholder="e.g. ₹25,000 + Trophy"
            value={form.firstPrize}
            onChange={(e) => setField("firstPrize", e.target.value)}
            disabled={disabled}
          />
          <Input
            label="2nd prize"
            placeholder="e.g. ₹15,000"
            value={form.secondPrize}
            onChange={(e) => setField("secondPrize", e.target.value)}
            disabled={disabled}
          />
          <Input
            label="3rd prize"
            placeholder="e.g. ₹10,000"
            value={form.thirdPrize}
            onChange={(e) => setField("thirdPrize", e.target.value)}
            disabled={disabled}
          />
        </div>
      </section>

      {/* Sponsors */}
      {canReadSponsors && (
        <section className="rounded-[16px] border border-[var(--card-line)] bg-[var(--card-solid)] p-5 space-y-4">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <h2 className="text-sm font-semibold text-[var(--ink-primary)] flex items-center gap-2">
              <Handshake className="h-4 w-4 text-[var(--ink-secondary)]" />
              <span>Sponsors</span>
            </h2>
            <Link
              href={`/fests/${encodeURIComponent(festSlug)}/sponsors`}
              className="text-xs font-medium text-[var(--color-blue)] hover:underline"
            >
              Manage sponsors
            </Link>
          </div>

          {festSponsors.length === 0 ? (
            <p className="text-xs text-[var(--ink-tertiary)]">
              No sponsors added to this fest yet. Add them on the Sponsors page
              to link them here.
            </p>
          ) : (
            <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 gap-2.5">
              {festSponsors.map((sp) => {
                const selected = form.sponsorIds.includes(sp.id);
                const logoSrc = resolveMediaUrl(sp.logo_url);
                return (
                  <button
                    key={sp.id}
                    type="button"
                    disabled={disabled}
                    onClick={() => {
                      setForm((prev) => ({
                        ...prev,
                        sponsorIds: prev.sponsorIds.includes(sp.id)
                          ? prev.sponsorIds.filter((id) => id !== sp.id)
                          : [...prev.sponsorIds, sp.id],
                      }));
                      if (saveError) setSaveError(null);
                    }}
                    className={`flex items-center gap-3 rounded-[10px] border p-3 text-left transition-colors cursor-pointer disabled:opacity-70 ${
                      selected
                        ? "border-[var(--color-blue)] bg-[var(--color-blue)]/[0.06]"
                        : "border-[var(--card-line)] bg-[var(--card-solid-subtle)]/40 hover:border-[var(--ink-tertiary)]/50"
                    }`}
                  >
                    <div className="flex h-9 w-9 shrink-0 items-center justify-center overflow-hidden rounded-[8px] border border-[var(--card-line)] bg-[var(--card-solid)] text-[10px] font-bold text-[var(--ink-primary)]">
                      {logoSrc ? (
                        // eslint-disable-next-line @next/next/no-img-element
                        <img
                          src={logoSrc}
                          alt={`${sp.name} logo`}
                          className="h-full w-full object-contain p-0.5"
                        />
                      ) : (
                        <span>{sp.name.slice(0, 2).toUpperCase()}</span>
                      )}
                    </div>
                    <div className="min-w-0 flex-1">
                      <p className="text-xs font-semibold text-[var(--ink-primary)] truncate">
                        {sp.name}
                      </p>
                      <p className="text-[11px] text-[var(--ink-secondary)] truncate">
                        {sp.title}
                      </p>
                    </div>
                    <span
                      className={`flex h-4 w-4 shrink-0 items-center justify-center rounded-[4px] border ${
                        selected
                          ? "border-[var(--color-blue)] bg-[var(--color-blue)] text-white"
                          : "border-[var(--card-line)] bg-[var(--card-solid)]"
                      }`}
                    >
                      {selected && <Check className="h-3 w-3" />}
                    </span>
                  </button>
                );
              })}
            </div>
          )}
        </section>
      )}

      {/* Danger Zone */}
      {canDelete && (
        <section className="rounded-[16px] border border-[var(--color-coral-border)] bg-[var(--card-solid)] p-5 flex flex-col sm:flex-row sm:items-center justify-between gap-3">
          <div>
            <h2 className="text-sm font-semibold text-[var(--ink-primary)]">
              Delete event
            </h2>
            <p className="text-xs text-[var(--ink-secondary)] mt-0.5">
              Permanently remove this event and all associated data.
            </p>
          </div>
          <Button
            type="button"
            variant="destructive"
            size="sm"
            onClick={() => {
              setDeleteConfirmName("");
              setDeleteOpen(true);
            }}
            className="gap-1.5 shrink-0"
          >
            <Trash2 className="h-3.5 w-3.5" />
            <span>Delete event</span>
          </Button>
        </section>
      )}

      {/* Sticky Save Bar when dirty */}
      {canEdit && isDirty && (
        <div className="sticky bottom-4 z-20 flex flex-wrap items-center justify-between gap-3 rounded-[14px] border border-[var(--card-line)] bg-[var(--card-solid)]/95 px-4 py-3 shadow-[var(--shadow-container)] backdrop-blur-sm">
          <span className="text-xs font-medium text-[var(--ink-secondary)]">
            You have unsaved changes.
          </span>
          <div className="flex items-center gap-2">
            <Button
              type="button"
              variant="outline"
              size="sm"
              onClick={handleDiscard}
              disabled={updateEvent.isPending}
            >
              Discard
            </Button>
            <Button
              type="submit"
              variant="primary"
              size="sm"
              isLoading={updateEvent.isPending}
            >
              Save changes
            </Button>
          </div>
        </div>
      )}

      {/* Delete Confirmation Dialog */}
      <Dialog
        open={deleteOpen}
        onClose={() => {
          if (deleteEvent.isPending) return;
          setDeleteOpen(false);
          setDeleteConfirmName("");
        }}
        title="Delete Event?"
        description={`Permanently delete "${event.name}" and its registrations, teams, and settings.`}
        footer={
          <div className="flex justify-end gap-2">
            <Button
              type="button"
              variant="outline"
              size="sm"
              onClick={() => {
                setDeleteOpen(false);
                setDeleteConfirmName("");
              }}
              disabled={deleteEvent.isPending}
            >
              Cancel
            </Button>
            <Button
              type="button"
              variant="destructive"
              size="sm"
              onClick={() => void handleConfirmDelete()}
              disabled={deleteConfirmName.trim() !== event.name}
              isLoading={deleteEvent.isPending}
            >
              Delete event
            </Button>
          </div>
        }
      >
        <div className="space-y-3 font-sans text-xs">
          <p className="text-[var(--ink-secondary)]">
            This action cannot be undone. Type{" "}
            <span className="font-semibold text-[var(--ink-primary)] select-all">
              {event.name}
            </span>{" "}
            to confirm.
          </p>
          <Input
            placeholder={event.name}
            value={deleteConfirmName}
            onChange={(e) => setDeleteConfirmName(e.target.value)}
            disabled={deleteEvent.isPending}
            autoComplete="off"
          />
        </div>
      </Dialog>
      </form>
      )}
    </div>
  );
}

export default function EventDetailPageClient({
  eventSlug,
}: {
  eventSlug: string;
}) {
  const router = useRouter();
  const {
    slug,
    fest,
    isLoading: workspaceLoading,
    canReadEvents,
    canUpdateEvents,
    canDeleteEvents,
    canReadMembers,
    canReadSponsors,
  } = useFestWorkspace();

  useEffect(() => {
    if (!workspaceLoading && fest && !canReadEvents) {
      router.replace(`/fests/${encodeURIComponent(slug)}`);
    }
  }, [workspaceLoading, fest, canReadEvents, slug, router]);

  const {
    data: event,
    isLoading: eventLoading,
    isError,
    error,
    refetch,
  } = useFestEvent(slug, eventSlug, {
    enabled: Boolean(fest) && canReadEvents && Boolean(eventSlug),
  });

  if (workspaceLoading || eventLoading || !fest || !canReadEvents) {
    return <AdminTablePageSkeleton />;
  }

  if (isError || !event) {
    return (
      <div className="space-y-4 font-sans">
        <Link
          href={`/fests/${encodeURIComponent(slug)}/events`}
          className="inline-flex items-center gap-1.5 text-xs font-medium text-[var(--ink-secondary)] hover:text-[var(--ink-primary)]"
        >
          <ArrowLeft className="h-3.5 w-3.5" />
          <span>Back to events</span>
        </Link>
        <Alert variant="error" title="Could not load event">
          <div className="flex flex-col sm:flex-row sm:items-center justify-between gap-2">
            <span>
              {apiErrorMessage(error, "Event not found or failed to load.")}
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
      </div>
    );
  }

  return (
    <EventDetailEditor
      key={`${event.id}-${event.updated_at}`}
      festSlug={slug}
      event={event}
      canEdit={canUpdateEvents}
      canDelete={canDeleteEvents}
      canReadMembers={canReadMembers}
      canReadSponsors={canReadSponsors}
    />
  );
}
