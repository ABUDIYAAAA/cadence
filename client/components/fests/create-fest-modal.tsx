"use client";

import React, { useEffect, useMemo, useRef, useState } from "react";
import {
  ArrowRight,
  CheckCircle2,
  ImagePlus,
  Mail,
  Plus,
  Trash2,
  Upload,
  UserPlus,
  XCircle,
} from "lucide-react";
import { useCheckSlug, useCreateFest } from "@/hooks/fests/use-fests";
import { useFestGroups } from "@/hooks/fests/use-fest-roles";
import {
  useAddFestMember,
  useFestMembers,
  useRemoveFestMember,
} from "@/hooks/fests/use-fest-members";
import { festsService } from "@/services/fests.service";
import { useToast } from "@/providers/toast-provider";
import { apiErrorMessage } from "@/lib/utils";
import type { FestResponse } from "@/types/fests";
import { Alert } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Dialog } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Select } from "@/components/ui/select";
import { Spinner } from "@/components/ui/spinner";

const MAX_LOGO_BYTES = 10 * 1024 * 1024; // 10 MB (matches backend media.MaxUploadBytes)
const ALLOWED_LOGO_TYPES = new Set(["image/jpeg", "image/png", "image/webp"]);

function slugifyFestName(value: string): string {
  return value
    .toLowerCase()
    .trim()
    .replace(/[^a-z0-9]+/g, "-")
    .replace(/^-+|-+$/g, "")
    .slice(0, 64);
}

function toISODate(dateStr: string): string | undefined {
  if (!dateStr.trim()) return undefined;
  const parsed = new Date(`${dateStr}T00:00:00.000Z`);
  return Number.isNaN(parsed.getTime()) ? undefined : parsed.toISOString();
}

interface CreateFestModalProps {
  open: boolean;
  onClose: () => void;
  onComplete: (fest: FestResponse) => void | Promise<void>;
}

export function CreateFestModal({
  open,
  onClose,
  onComplete,
}: CreateFestModalProps) {
  const toast = useToast();
  const createFestMutation = useCreateFest();

  // Step state: 1 = Fest details, 2 = Invite teammates
  const [step, setStep] = useState<1 | 2>(1);
  const [createdFest, setCreatedFest] = useState<FestResponse | null>(null);

  // Step 1 fields
  const [name, setName] = useState("");
  const [slug, setSlug] = useState("");
  const [slugTouched, setSlugTouched] = useState(false);
  const [debouncedSlug, setDebouncedSlug] = useState("");
  const [startDate, setStartDate] = useState("");
  const [endDate, setEndDate] = useState("");
  const [logoFile, setLogoFile] = useState<File | null>(null);
  const [logoPreview, setLogoPreview] = useState<string | null>(null);
  const [logoError, setLogoError] = useState<string | null>(null);
  const [step1Error, setStep1Error] = useState<string | null>(null);
  const [fieldErrors, setFieldErrors] = useState<{
    name?: string;
    slug?: string;
    endDate?: string;
  }>({});
  const [isSubmittingStep1, setIsSubmittingStep1] = useState(false);
  const fileInputRef = useRef<HTMLInputElement>(null);

  // Step 2 fields
  const [inviteEmail, setInviteEmail] = useState("");
  const [inviteName, setInviteName] = useState("");
  const [selectedGroupIds, setSelectedGroupIds] = useState<string[] | null>(null);
  const [inviteError, setInviteError] = useState<string | null>(null);
  const [isFinishing, setIsFinishing] = useState(false);

  // Debounce slug for live availability check
  useEffect(() => {
    const candidate = (slug.trim() || slugifyFestName(name)).toLowerCase();
    const timer = setTimeout(() => {
      setDebouncedSlug(candidate);
    }, 400);
    return () => clearTimeout(timer);
  }, [slug, name]);

  // Clean up preview blob URL
  useEffect(() => {
    return () => {
      if (logoPreview) {
        URL.revokeObjectURL(logoPreview);
      }
    };
  }, [logoPreview]);

  const { data: slugCheck, isFetching: checkingSlug } = useCheckSlug(
    debouncedSlug,
    {
      enabled: open && step === 1 && debouncedSlug.length >= 3,
    }
  );

  const createdSlug = createdFest?.slug ?? null;
  const { data: groups = [], isLoading: loadingGroups } = useFestGroups(
    createdSlug,
    {
      enabled: open && step === 2 && Boolean(createdSlug),
    }
  );
  const { data: members = [], isLoading: loadingMembers } = useFestMembers(
    createdSlug,
    {
      enabled: open && step === 2 && Boolean(createdSlug),
    }
  );
  const addMemberMutation = useAddFestMember(createdSlug ?? "");
  const removeMemberMutation = useRemoveFestMember(createdSlug ?? "");

  // Assignable groups (exclude system owner group)
  const assignableGroups = useMemo(
    () => groups.filter((g) => !(g.is_system && g.name === "owner")),
    [groups]
  );

  // Default to the organiser group (or first assignable group) until user edits selection
  const activeGroupIds = useMemo(() => {
    if (selectedGroupIds !== null) return selectedGroupIds;
    if (assignableGroups.length === 0) return [];
    const organiser = assignableGroups.find((g) => g.is_organiser);
    return organiser ? [organiser.id] : [assignableGroups[0].id];
  }, [selectedGroupIds, assignableGroups]);

  const resetAll = () => {
    setStep(1);
    setCreatedFest(null);
    setName("");
    setSlug("");
    setSlugTouched(false);
    setDebouncedSlug("");
    setStartDate("");
    setEndDate("");
    if (logoPreview) URL.revokeObjectURL(logoPreview);
    setLogoFile(null);
    setLogoPreview(null);
    setLogoError(null);
    setStep1Error(null);
    setFieldErrors({});
    setIsSubmittingStep1(false);
    setInviteEmail("");
    setInviteName("");
    setSelectedGroupIds(null);
    setInviteError(null);
    setIsFinishing(false);
  };

  const handleClose = () => {
    if (isSubmittingStep1 || isFinishing) return;
    resetAll();
    onClose();
  };

  const handleLogoFileChange = (e: React.ChangeEvent<HTMLInputElement>) => {
    setLogoError(null);
    const file = e.target.files?.[0];
    e.target.value = "";
    if (!file) return;

    if (!ALLOWED_LOGO_TYPES.has(file.type)) {
      setLogoError("Logo must be a JPEG, PNG, or WebP image.");
      return;
    }
    if (file.size > MAX_LOGO_BYTES) {
      setLogoError("Logo exceeds the 10 MB maximum size.");
      return;
    }

    if (logoPreview) URL.revokeObjectURL(logoPreview);
    setLogoFile(file);
    setLogoPreview(URL.createObjectURL(file));
  };

  const handleRemoveLogo = () => {
    setLogoError(null);
    if (logoPreview) URL.revokeObjectURL(logoPreview);
    setLogoFile(null);
    setLogoPreview(null);
  };

  const handleStep1Submit = async (e: React.FormEvent) => {
    e.preventDefault();
    setStep1Error(null);

    const trimmedName = name.trim();
    const trimmedSlug = slug.trim().toLowerCase();

    const nextErrors: { name?: string; slug?: string; endDate?: string } = {};
    if (trimmedName.length < 2 || trimmedName.length > 200) {
      nextErrors.name = "Name must be between 2 and 200 characters.";
    }
    if (trimmedSlug && trimmedSlug.length < 3) {
      nextErrors.slug = "Slug must be at least 3 characters.";
    }
    if (startDate && endDate && endDate < startDate) {
      nextErrors.endDate = "End date must be on or after start date.";
    }
    if (Object.keys(nextErrors).length > 0) {
      setFieldErrors(nextErrors);
      return;
    }
    setFieldErrors({});

    setIsSubmittingStep1(true);
    try {
      const fest = await createFestMutation.mutateAsync({
        name: trimmedName,
        slug: trimmedSlug || undefined,
        start_date: toISODate(startDate),
        end_date: toISODate(endDate),
      });

      if (logoFile) {
        try {
          await festsService.uploadLogo(fest.slug, logoFile);
        } catch (uploadErr) {
          toast.warning(
            apiErrorMessage(
              uploadErr,
              "Fest created, but logo upload could not be queued."
            ),
            "Logo skipped"
          );
        }
      }

      setCreatedFest(fest);
      setStep(2);
      toast.success(`"${fest.name}" created. Invite your teammates next.`, "Fest created");
    } catch (err) {
      setStep1Error(apiErrorMessage(err, "Failed to create fest."));
    } finally {
      setIsSubmittingStep1(false);
    }
  };

  const handleInviteSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!createdFest) return;
    setInviteError(null);

    const email = inviteEmail.trim().toLowerCase();
    if (!email || !email.includes("@")) {
      setInviteError("Please enter a valid email address.");
      return;
    }
    const displayName = inviteName.trim();
    if (!displayName) {
      setInviteError("Please enter a display name.");
      return;
    }

    try {
      await addMemberMutation.mutateAsync({
        email,
        name: displayName,
        role_ids: activeGroupIds.length > 0 ? activeGroupIds : undefined,
      });
      setInviteEmail("");
      setInviteName("");
      toast.success(`Invited ${email}`, "Teammate added");
    } catch (err) {
      setInviteError(apiErrorMessage(err, "Failed to invite teammate."));
    }
  };

  const handleRemoveMember = async (memberId: string, email: string) => {
    if (!createdFest) return;
    try {
      await removeMemberMutation.mutateAsync(memberId);
      toast.info(`Removed ${email}`);
    } catch (err) {
      toast.error(apiErrorMessage(err, "Failed to remove member."), "Error");
    }
  };

  const handleSkip = async () => {
    if (!createdFest) return;
    setIsFinishing(true);
    try {
      await onComplete(createdFest);
      resetAll();
      onClose();
    } finally {
      setIsFinishing(false);
    }
  };

  const handleFinish = async () => {
    if (!createdFest) return;
    setInviteError(null);
    setIsFinishing(true);

    try {
      const pendingEmail = inviteEmail.trim().toLowerCase();
      if (pendingEmail) {
        if (!pendingEmail.includes("@")) {
          setInviteError("Please enter a valid email address.");
          return;
        }
        const pendingName = inviteName.trim();
        if (!pendingName) {
          setInviteError("Please enter a display name.");
          return;
        }
        await addMemberMutation.mutateAsync({
          email: pendingEmail,
          name: pendingName,
          role_ids: activeGroupIds.length > 0 ? activeGroupIds : undefined,
        });
        setInviteEmail("");
        setInviteName("");
        toast.success(`Invited ${pendingEmail}`, "Teammate added");
      }

      await onComplete(createdFest);
      resetAll();
      onClose();
    } catch (err) {
      setInviteError(apiErrorMessage(err, "Failed to invite teammate."));
    } finally {
      setIsFinishing(false);
    }
  };

  const invitedMembers = useMemo(
    () =>
      members.filter(
        (m) => !m.groups.some((g) => g.is_system && g.name === "owner")
      ),
    [members]
  );

  return (
    <Dialog
      open={open}
      onClose={handleClose}
      title={step === 1 ? "Create a new fest" : "Invite teammates"}
      description={
        step === 1
          ? "Step 1 of 2 — Set up your fest name, URL slug, dates, and optional logo."
          : `Step 2 of 2 — Add organisers or teammates to ${createdFest?.name ?? "your fest"}.`
      }
      footer={
        step === 1 ? (
          <div className="flex w-full items-center justify-between gap-2">
            <div className="flex items-center gap-1.5 text-[11px] text-[var(--ink-tertiary)]">
              <span className="h-1.5 w-5 rounded-full bg-[var(--color-blue)]" />
              <span className="h-1.5 w-2 rounded-full bg-[var(--card-line)]" />
              <span className="ml-1 font-medium">1 / 2</span>
            </div>
            <div className="flex items-center gap-2">
              <Button
                variant="outline"
                size="sm"
                type="button"
                onClick={handleClose}
                disabled={isSubmittingStep1}
              >
                Cancel
              </Button>
              <Button
                variant="primary"
                size="sm"
                type="submit"
                form="create-fest-step1-form"
                isLoading={isSubmittingStep1}
                className="gap-1.5"
              >
                <span>Continue</span>
                <ArrowRight className="h-3.5 w-3.5" />
              </Button>
            </div>
          </div>
        ) : (
          <div className="flex w-full items-center justify-between gap-2">
            <div className="flex items-center gap-1.5 text-[11px] text-[var(--ink-tertiary)]">
              <span className="h-1.5 w-2 rounded-full bg-[var(--color-emerald)]" />
              <span className="h-1.5 w-5 rounded-full bg-[var(--color-blue)]" />
              <span className="ml-1 font-medium">2 / 2</span>
            </div>
            <div className="flex items-center gap-2">
              <Button
                variant="outline"
                size="sm"
                type="button"
                onClick={handleSkip}
                disabled={isFinishing}
              >
                Skip for now
              </Button>
              <Button
                variant="primary"
                size="sm"
                type="button"
                onClick={handleFinish}
                isLoading={isFinishing}
                className="gap-1.5"
              >
                <span>Enter workspace</span>
                <ArrowRight className="h-3.5 w-3.5" />
              </Button>
            </div>
          </div>
        )
      }
    >
      {step === 1 ? (
        <form
          id="create-fest-step1-form"
          onSubmit={handleStep1Submit}
          className="space-y-3.5 font-sans text-xs"
        >
          {step1Error && (
            <Alert variant="error" title="Could not create fest">
              {step1Error}
            </Alert>
          )}

          <Input
            label="Fest Name *"
            placeholder="e.g. TechFest 2026"
            value={name}
            onChange={(e) => {
              const val = e.target.value;
              setName(val);
              if (fieldErrors.name) {
                setFieldErrors((prev) => ({ ...prev, name: undefined }));
              }
              if (!slugTouched) {
                setSlug(slugifyFestName(val));
              }
            }}
            error={fieldErrors.name}
            disabled={isSubmittingStep1}
            required
          />

          <div className="space-y-1.5">
            <Input
              label="URL Slug (optional)"
              placeholder="e.g. techfest-2026"
              value={slug}
              onChange={(e) => {
                setSlugTouched(true);
                setSlug(e.target.value.toLowerCase());
                if (fieldErrors.slug) {
                  setFieldErrors((prev) => ({ ...prev, slug: undefined }));
                }
              }}
              error={fieldErrors.slug}
              disabled={isSubmittingStep1}
            />

            {debouncedSlug.length >= 3 && (
              <div className="flex flex-wrap items-center gap-2 text-[11px]">
                {checkingSlug ? (
                  <span className="inline-flex items-center gap-1.5 text-[var(--ink-tertiary)]">
                    <Spinner size="sm" />
                    Checking availability...
                  </span>
                ) : slugCheck?.valid && slugCheck.available ? (
                  <span className="inline-flex items-center gap-1 text-[var(--color-emerald)] font-medium">
                    <CheckCircle2 className="h-3.5 w-3.5" />
                    <span>{slugCheck.slug} is available</span>
                  </span>
                ) : slugCheck ? (
                  <div className="flex flex-wrap items-center gap-2">
                    <span className="inline-flex items-center gap-1 text-[var(--color-coral)]">
                      <XCircle className="h-3.5 w-3.5" />
                      <span>{slugCheck.reason || "Slug is not available"}</span>
                    </span>
                    {slugCheck.suggestion && (
                      <button
                        type="button"
                        onClick={() => {
                          setSlugTouched(true);
                          setSlug(slugCheck.suggestion!);
                        }}
                        className="rounded-full border border-[var(--card-line)] bg-[var(--card-solid-subtle)] px-2 py-0.5 text-[11px] font-mono text-[var(--ink-primary)] hover:border-[var(--color-blue)] cursor-pointer transition-colors"
                      >
                        Use {slugCheck.suggestion}
                      </button>
                    )}
                  </div>
                ) : null}
              </div>
            )}
          </div>

          <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
            <Input
              label="Start Date (optional)"
              type="date"
              value={startDate}
              onChange={(e) => {
                setStartDate(e.target.value);
                if (fieldErrors.endDate) {
                  setFieldErrors((prev) => ({ ...prev, endDate: undefined }));
                }
              }}
              disabled={isSubmittingStep1}
            />
            <Input
              label="End Date (optional)"
              type="date"
              value={endDate}
              min={startDate || undefined}
              onChange={(e) => {
                setEndDate(e.target.value);
                if (fieldErrors.endDate) {
                  setFieldErrors((prev) => ({ ...prev, endDate: undefined }));
                }
              }}
              error={fieldErrors.endDate}
              disabled={isSubmittingStep1}
            />
          </div>

          {/* Optional Logo Upload */}
          <div className="space-y-1.5">
            <label className="block text-xs font-medium text-[var(--ink-secondary)]">
              Fest Logo (optional)
            </label>
            <div className="flex items-center gap-3 rounded-[10px] border border-[var(--card-line)] bg-[var(--card-solid-subtle)] p-2.5">
              <div className="flex h-11 w-11 shrink-0 items-center justify-center overflow-hidden rounded-[8px] border border-[var(--card-line)] bg-[var(--card-solid)]">
                {logoPreview ? (
                  // eslint-disable-next-line @next/next/no-img-element
                  <img
                    src={logoPreview}
                    alt="Fest logo preview"
                    className="h-full w-full object-cover"
                  />
                ) : (
                  <ImagePlus className="h-4 w-4 text-[var(--ink-tertiary)]" />
                )}
              </div>

              <div className="flex flex-1 flex-wrap items-center gap-2 min-w-0">
                <input
                  ref={fileInputRef}
                  type="file"
                  accept="image/jpeg,image/png,image/webp"
                  onChange={handleLogoFileChange}
                  disabled={isSubmittingStep1}
                  className="hidden"
                />
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  disabled={isSubmittingStep1}
                  onClick={() => fileInputRef.current?.click()}
                  className="h-8 text-xs gap-1.5"
                >
                  <Upload className="h-3.5 w-3.5" />
                  <span>{logoFile ? "Change logo" : "Upload logo"}</span>
                </Button>

                {logoFile && (
                  <Button
                    type="button"
                    variant="ghost"
                    size="sm"
                    disabled={isSubmittingStep1}
                    onClick={handleRemoveLogo}
                    className="h-8 px-2 text-xs text-[var(--color-coral)] hover:bg-[var(--color-coral-dim)] gap-1"
                  >
                    <Trash2 className="h-3.5 w-3.5" />
                    <span>Remove</span>
                  </Button>
                )}

                <span className="text-[11px] text-[var(--ink-tertiary)]">
                  JPEG, PNG, or WebP up to 10 MB
                </span>
              </div>
            </div>
            {logoError && (
              <p className="text-[11px] text-[var(--color-coral)]">
                {logoError}
              </p>
            )}
          </div>
        </form>
      ) : (
        <div className="space-y-4 font-sans text-xs">
          <div className="rounded-[10px] border border-[var(--card-line)] bg-[var(--card-solid-subtle)] px-3 py-2.5 flex items-center justify-between gap-2">
            <div className="min-w-0">
              <p className="font-semibold text-[var(--ink-primary)] truncate">
                {createdFest?.name}
              </p>
              <p className="text-[11px] font-mono text-[var(--ink-secondary)] truncate">
                /fests/{createdFest?.slug}
              </p>
            </div>
            <Badge variant="emerald" dot size="sm">
              Created
            </Badge>
          </div>

          <form onSubmit={handleInviteSubmit} className="space-y-3">
            {inviteError && (
              <Alert variant="error" title="Could not invite teammate">
                {inviteError}
              </Alert>
            )}

            <div className="grid grid-cols-1 sm:grid-cols-2 gap-2.5">
              <Input
                label="Teammate Email *"
                type="email"
                placeholder="teammate@college.edu"
                value={inviteEmail}
                onChange={(e) => {
                  setInviteEmail(e.target.value);
                  if (inviteError) setInviteError(null);
                }}
                disabled={addMemberMutation.isPending}
              />
              <Input
                label="Display Name *"
                placeholder="Full name"
                value={inviteName}
                onChange={(e) => {
                  setInviteName(e.target.value);
                  if (inviteError) setInviteError(null);
                }}
                disabled={addMemberMutation.isPending}
              />
            </div>

            <div className="flex justify-end">
              <Button
                type="submit"
                variant="primary"
                size="sm"
                className="h-9 px-3 text-xs gap-1.5 shrink-0"
                isLoading={addMemberMutation.isPending}
              >
                <Plus className="h-3.5 w-3.5" />
                <span>Add</span>
              </Button>
            </div>

            <div className="space-y-1.5">
              {loadingGroups ? (
                <div className="flex items-center gap-2 text-[11px] text-[var(--ink-tertiary)] py-1">
                  <Spinner size="sm" />
                  <span>Loading roles...</span>
                </div>
              ) : assignableGroups.length === 0 ? (
                <p className="text-[11px] text-[var(--ink-tertiary)]">
                  Default member access will be assigned.
                </p>
              ) : (
                <Select
                  label="Role"
                  value={activeGroupIds[0] ?? ""}
                  onChange={(e) => {
                    if (e.target.value) {
                      setSelectedGroupIds([e.target.value]);
                    }
                  }}
                  options={assignableGroups.map((group) => ({
                    value: group.id,
                    label:
                      group.name.charAt(0).toUpperCase() + group.name.slice(1),
                  }))}
                  placeholder="Select a role"
                  className="h-9 text-xs"
                />
              )}
            </div>
          </form>

          {/* Added teammates list */}
          <div className="space-y-2 pt-2 border-t border-[var(--card-line)]">
            <div className="flex items-center justify-between">
              <span className="text-xs font-semibold text-[var(--ink-primary)] flex items-center gap-1.5">
                <UserPlus className="h-3.5 w-3.5 text-[var(--ink-secondary)]" />
                <span>Invited teammates ({invitedMembers.length})</span>
              </span>
            </div>

            {loadingMembers ? (
              <div className="flex items-center gap-2 py-3 text-[11px] text-[var(--ink-tertiary)]">
                <Spinner size="sm" />
                <span>Loading members...</span>
              </div>
            ) : invitedMembers.length === 0 ? (
              <p className="rounded-[10px] border border-dashed border-[var(--card-line)] px-3 py-4 text-center text-[11px] text-[var(--ink-tertiary)]">
                No teammates added yet. You can invite teammates now or anytime later from your workspace.
              </p>
            ) : (
              <ul className="space-y-1.5 max-h-44 overflow-y-auto pr-0.5">
                {invitedMembers.map((member) => (
                  <li
                    key={member.id}
                    className="flex items-center justify-between gap-2 rounded-[10px] border border-[var(--card-line)] bg-[var(--card-solid-subtle)] px-3 py-2"
                  >
                    <div className="flex items-center gap-2 min-w-0">
                      <Mail className="h-3.5 w-3.5 shrink-0 text-[var(--ink-tertiary)]" />
                      <div className="min-w-0">
                        <p className="text-xs font-medium text-[var(--ink-primary)] truncate">
                          {member.name || member.email}
                        </p>
                        {member.name && (
                          <p className="text-[11px] text-[var(--ink-secondary)] truncate">
                            {member.email}
                          </p>
                        )}
                      </div>
                    </div>

                    <div className="flex items-center gap-1.5 shrink-0">
                      {member.groups.map((g) => (
                        <Badge
                          key={g.id}
                          variant="subtle"
                          size="sm"
                          className="capitalize"
                        >
                          {g.name}
                        </Badge>
                      ))}
                      {member.pending && (
                        <Badge variant="amber" size="sm">
                          Pending
                        </Badge>
                      )}
                      <button
                        type="button"
                        aria-label={`Remove ${member.email}`}
                        disabled={removeMemberMutation.isPending}
                        onClick={() =>
                          handleRemoveMember(member.id, member.email)
                        }
                        className="flex h-7 w-7 items-center justify-center rounded-[6px] text-[var(--ink-tertiary)] hover:text-[var(--color-coral)] hover:bg-[var(--color-coral-dim)] transition-colors cursor-pointer"
                      >
                        <Trash2 className="h-3.5 w-3.5" />
                      </button>
                    </div>
                  </li>
                ))}
              </ul>
            )}
          </div>
        </div>
      )}
    </Dialog>
  );
}
