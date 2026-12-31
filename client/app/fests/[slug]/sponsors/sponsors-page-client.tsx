"use client";

import React, { useEffect, useMemo, useRef, useState } from "react";
import { useRouter } from "next/navigation";
import {
  Edit2,
  ExternalLink,
  ImagePlus,
  Plus,
  RefreshCw,
  Search,
  Trash2,
  Upload,
  X,
} from "lucide-react";
import { useFestWorkspace } from "@/providers/fest-workspace-provider";
import { useToast } from "@/providers/toast-provider";
import {
  useCreateSponsor,
  useDeleteSponsor,
  useFestSponsors,
  useUpdateSponsor,
  useUploadSponsorLogo,
} from "@/hooks/fests/use-sponsors";
import { resolveMediaUrl } from "@/lib/api-client";
import { apiErrorMessage } from "@/lib/utils";
import type { SponsorResponse } from "@/types/sponsors";
import { Alert } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Dialog } from "@/components/ui/dialog";
import { EmptyState } from "@/components/ui/empty-state";
import { Input } from "@/components/ui/input";
import { AdminTablePageSkeleton, Skeleton } from "@/components/ui/skeleton";

const MAX_LOGO_BYTES = 10 * 1024 * 1024;
const ALLOWED_LOGO_TYPES = new Set(["image/jpeg", "image/png", "image/webp"]);

function getInitials(name: string): string {
  const words = name.trim().split(/\s+/).filter(Boolean);
  if (words.length === 0) return "SP";
  if (words.length === 1) return words[0].slice(0, 2).toUpperCase();
  return `${words[0][0]}${words[1][0]}`.toUpperCase();
}

function SponsorFormDialog({
  open,
  sponsor,
  onClose,
  onSubmit,
  isPending,
}: {
  open: boolean;
  sponsor: SponsorResponse | null;
  onClose: () => void;
  onSubmit: (
    payload: {
      name: string;
      title: string;
      website_url: string | null;
    },
    logoFile: File | null
  ) => Promise<void>;
  isPending: boolean;
}) {
  return (
    <Dialog
      open={open}
      onClose={() => {
        if (!isPending) onClose();
      }}
      title={sponsor ? "Edit Sponsor" : "Add Sponsor"}
      description="Set the sponsor name, title/tier, optional website, and logo."
      footer={
        <div className="flex justify-end gap-2">
          <Button
            type="button"
            variant="outline"
            size="sm"
            onClick={onClose}
            disabled={isPending}
          >
            Cancel
          </Button>
          <Button
            type="submit"
            variant="primary"
            size="sm"
            form="sponsor-form"
            isLoading={isPending}
          >
            {sponsor ? "Save changes" : "Add sponsor"}
          </Button>
        </div>
      }
    >
      {open && (
        <SponsorFormInner
          key={sponsor?.id ?? "new-sponsor"}
          sponsor={sponsor}
          onClose={onClose}
          onSubmit={onSubmit}
          isPending={isPending}
        />
      )}
    </Dialog>
  );
}

function SponsorFormInner({
  sponsor,
  onClose,
  onSubmit,
  isPending,
}: {
  sponsor: SponsorResponse | null;
  onClose: () => void;
  onSubmit: (
    payload: {
      name: string;
      title: string;
      website_url: string | null;
    },
    logoFile: File | null
  ) => Promise<void>;
  isPending: boolean;
}) {
  const [name, setName] = useState(sponsor?.name ?? "");
  const [title, setTitle] = useState(sponsor?.title ?? "");
  const [websiteURL, setWebsiteURL] = useState(sponsor?.website_url ?? "");
  const [logoFile, setLogoFile] = useState<File | null>(null);
  const [logoPreview, setLogoPreview] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const fileInputRef = useRef<HTMLInputElement>(null);

  useEffect(() => {
    return () => {
      if (logoPreview) URL.revokeObjectURL(logoPreview);
    };
  }, [logoPreview]);

  const handleFileChange = (e: React.ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0];
    e.target.value = "";
    if (!file) return;
    if (!ALLOWED_LOGO_TYPES.has(file.type)) {
      setError("Logo must be a JPEG, PNG, or WebP image.");
      return;
    }
    if (file.size > MAX_LOGO_BYTES) {
      setError("Logo exceeds maximum size of 10 MB.");
      return;
    }
    setError(null);
    if (logoPreview) URL.revokeObjectURL(logoPreview);
    setLogoFile(file);
    setLogoPreview(URL.createObjectURL(file));
  };

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    setError(null);
    const trimmedName = name.trim();
    const trimmedTitle = title.trim();
    if (trimmedName.length < 2) {
      setError("Sponsor name must be at least 2 characters.");
      return;
    }
    if (!trimmedTitle) {
      setError("Sponsor title is required (e.g. Title Sponsor, Gold Partner).");
      return;
    }
    try {
      await onSubmit(
        {
          name: trimmedName,
          title: trimmedTitle,
          website_url: websiteURL.trim() || null,
        },
        logoFile
      );
      onClose();
    } catch (err) {
      setError(apiErrorMessage(err, "Failed to save sponsor."));
    }
  };

  const currentLogo = logoPreview || resolveMediaUrl(sponsor?.logo_url);

  return (
    <form
      id="sponsor-form"
      onSubmit={handleSubmit}
      className="space-y-4 font-sans text-xs"
    >
      {error && (
        <Alert variant="error" title="Could not save sponsor">
          {error}
        </Alert>
      )}

      {/* Logo Picker */}
      <div className="flex items-center gap-4">
        <div className="flex h-16 w-16 shrink-0 items-center justify-center overflow-hidden rounded-[12px] border border-[var(--card-line)] bg-[var(--card-solid-subtle)]">
          {currentLogo ? (
            // eslint-disable-next-line @next/next/no-img-element
            <img
              src={currentLogo}
              alt="Sponsor logo preview"
              className="h-full w-full object-contain p-1"
            />
          ) : (
            <ImagePlus className="h-5 w-5 text-[var(--ink-tertiary)]" />
          )}
        </div>
        <div className="space-y-1.5">
          <input
            ref={fileInputRef}
            type="file"
            accept="image/jpeg,image/png,image/webp"
            onChange={handleFileChange}
            className="hidden"
          />
          <Button
            type="button"
            variant="outline"
            size="sm"
            disabled={isPending}
            onClick={() => fileInputRef.current?.click()}
            className="h-8 px-3 text-xs gap-1.5"
          >
            <Upload className="h-3.5 w-3.5" />
            <span>{currentLogo ? "Replace logo" : "Upload logo"}</span>
          </Button>
          <p className="text-[11px] text-[var(--ink-tertiary)]">
            JPEG, PNG, or WebP (max 10 MB)
          </p>
        </div>
      </div>

      <Input
        label="Sponsor name *"
        placeholder="e.g. Acme Corp"
        value={name}
        onChange={(e) => setName(e.target.value)}
        disabled={isPending}
        required
        autoFocus
      />

      <Input
        label="Title / Tier *"
        placeholder="e.g. Title Sponsor, Gold Partner, Powered By"
        value={title}
        onChange={(e) => setTitle(e.target.value)}
        disabled={isPending}
        required
      />

      <Input
        label="Website URL (optional)"
        type="url"
        placeholder="https://example.com"
        value={websiteURL}
        onChange={(e) => setWebsiteURL(e.target.value)}
        disabled={isPending}
      />
    </form>
  );
}

export default function SponsorsPageClient() {
  const router = useRouter();
  const toast = useToast();
  const {
    slug,
    fest,
    isLoading: workspaceLoading,
    canReadSponsors,
    canCreateSponsors,
    canUpdateSponsors,
    canDeleteSponsors,
  } = useFestWorkspace();

  useEffect(() => {
    if (!workspaceLoading && fest && !canReadSponsors) {
      router.replace(`/fests/${encodeURIComponent(slug)}`);
    }
  }, [workspaceLoading, fest, canReadSponsors, slug, router]);

  const {
    data: sponsors = [],
    isLoading,
    isFetching,
    isError,
    error,
    refetch,
  } = useFestSponsors(slug, {
    enabled: Boolean(fest) && canReadSponsors,
  });

  const createSponsor = useCreateSponsor(slug);
  const updateSponsor = useUpdateSponsor(slug);
  const deleteSponsor = useDeleteSponsor(slug);
  const uploadLogo = useUploadSponsorLogo(slug);

  const [searchQuery, setSearchQuery] = useState("");
  const [dialogOpen, setDialogOpen] = useState(false);
  const [editing, setEditing] = useState<SponsorResponse | null>(null);
  const [deleting, setDeleting] = useState<SponsorResponse | null>(null);

  const filtered = useMemo(() => {
    const q = searchQuery.trim().toLowerCase();
    if (!q) return sponsors;
    return sponsors.filter(
      (s) =>
        s.name.toLowerCase().includes(q) || s.title.toLowerCase().includes(q)
    );
  }, [sponsors, searchQuery]);

  if (workspaceLoading || !fest || !canReadSponsors) {
    return <AdminTablePageSkeleton />;
  }

  const handleSave = async (
    payload: { name: string; title: string; website_url: string | null },
    logoFile: File | null
  ) => {
    if (editing) {
      const updated = await updateSponsor.mutateAsync({
        sponsorId: editing.id,
        payload,
      });
      if (logoFile) {
        await uploadLogo.mutateAsync({ sponsorId: updated.id, file: logoFile });
      }
      toast.success(`Updated "${updated.name}".`, "Sponsor updated");
    } else {
      const created = await createSponsor.mutateAsync(payload);
      if (logoFile) {
        await uploadLogo.mutateAsync({ sponsorId: created.id, file: logoFile });
      }
      toast.success(`Added "${created.name}".`, "Sponsor added");
    }
  };

  const handleDelete = async () => {
    if (!deleting) return;
    try {
      await deleteSponsor.mutateAsync(deleting.id);
      toast.info(`Removed sponsor "${deleting.name}".`);
      setDeleting(null);
    } catch (err) {
      toast.error(apiErrorMessage(err, "Failed to delete sponsor."), "Error");
    }
  };

  const isSaving =
    createSponsor.isPending || updateSponsor.isPending || uploadLogo.isPending;

  return (
    <div className="space-y-6 font-sans">
      <header className="flex flex-col sm:flex-row sm:items-center justify-between gap-4">
        <div>
          <h1 className="text-xl sm:text-2xl font-bold tracking-tight text-[var(--ink-primary)]">
            Sponsors
          </h1>
          <p className="text-sm text-[var(--ink-secondary)] mt-1">
            Manage sponsors and link them to events in {fest.name}.
          </p>
        </div>

        <div className="flex items-center gap-2 shrink-0">
          <Button
            variant="ghost"
            size="icon"
            onClick={() => refetch()}
            disabled={isFetching}
            aria-label="Refresh sponsors"
            title="Refresh sponsors"
            className="h-9 w-9"
          >
            <RefreshCw
              className={`h-4 w-4 ${isFetching ? "animate-spin" : ""}`}
            />
          </Button>
          {canCreateSponsors && (
            <Button
              variant="primary"
              size="sm"
              className="h-9 px-4 text-xs gap-1.5 font-semibold"
              onClick={() => {
                setEditing(null);
                setDialogOpen(true);
              }}
            >
              <Plus className="h-3.5 w-3.5" />
              <span>Add sponsor</span>
            </Button>
          )}
        </div>
      </header>

      {isError && (
        <Alert variant="error" title="Could not load sponsors">
          <div className="flex flex-col sm:flex-row sm:items-center justify-between gap-2">
            <span>{apiErrorMessage(error, "Failed to fetch sponsors.")}</span>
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

      {sponsors.length > 0 && (
        <div className="relative max-w-sm">
          <Search className="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 h-4 w-4 text-[var(--ink-tertiary)]" />
          <Input
            placeholder="Search sponsors..."
            value={searchQuery}
            onChange={(e) => setSearchQuery(e.target.value)}
            className="pl-9 pr-8 text-xs h-9"
          />
          {searchQuery && (
            <button
              type="button"
              onClick={() => setSearchQuery("")}
              aria-label="Clear search"
              className="absolute right-2.5 top-1/2 -translate-y-1/2 text-[var(--ink-tertiary)] hover:text-[var(--ink-primary)] cursor-pointer"
            >
              <X className="h-3.5 w-3.5" />
            </button>
          )}
        </div>
      )}

      {isLoading && sponsors.length === 0 ? (
        <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 gap-4">
          {Array.from({ length: 3 }).map((_, i) => (
            <Skeleton key={i} className="h-32 w-full rounded-[14px]" />
          ))}
        </div>
      ) : sponsors.length === 0 ? (
        <div className="rounded-[16px] border border-[var(--card-line)] bg-[var(--card-solid)] p-8">
          <EmptyState
            title="No sponsors yet"
            description="Add your fest sponsors here, upload their logos, and link them to any events they support."
            action={
              canCreateSponsors ? (
                <Button
                  variant="primary"
                  size="sm"
                  className="gap-1.5"
                  onClick={() => {
                    setEditing(null);
                    setDialogOpen(true);
                  }}
                >
                  <Plus className="h-3.5 w-3.5" />
                  <span>Add first sponsor</span>
                </Button>
              ) : undefined
            }
          />
        </div>
      ) : filtered.length === 0 ? (
        <div className="rounded-[16px] border border-[var(--card-line)] bg-[var(--card-solid)] p-8">
          <EmptyState
            title="No matching sponsors"
            description={`No sponsors matched "${searchQuery}".`}
            action={
              <Button
                variant="outline"
                size="sm"
                onClick={() => setSearchQuery("")}
              >
                Clear search
              </Button>
            }
          />
        </div>
      ) : (
        <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 gap-4">
          {filtered.map((sp) => {
            const logoSrc = resolveMediaUrl(sp.logo_url);
            return (
              <div
                key={sp.id}
                className="flex flex-col justify-between rounded-[14px] border border-[var(--card-line)] bg-[var(--card-solid)] p-4 shadow-[var(--shadow-card)] space-y-4"
              >
                <div className="flex items-start justify-between gap-3">
                  <div className="flex items-center gap-3 min-w-0">
                    <div className="flex h-12 w-12 shrink-0 items-center justify-center overflow-hidden rounded-[10px] border border-[var(--card-line)] bg-[var(--card-solid-subtle)] text-xs font-bold text-[var(--ink-primary)]">
                      {logoSrc ? (
                        // eslint-disable-next-line @next/next/no-img-element
                        <img
                          src={logoSrc}
                          alt={`${sp.name} logo`}
                          className="h-full w-full object-contain p-1"
                        />
                      ) : (
                        <span>{getInitials(sp.name)}</span>
                      )}
                    </div>
                    <div className="min-w-0">
                      <h2 className="text-sm font-semibold text-[var(--ink-primary)] truncate">
                        {sp.name}
                      </h2>
                      <div className="mt-1 flex flex-wrap items-center gap-1.5">
                        <Badge variant="subtle" size="sm">
                          {sp.title}
                        </Badge>
                        {sp.logo_status === "processing" && (
                          <Badge variant="amber" size="sm">
                            Processing
                          </Badge>
                        )}
                      </div>
                    </div>
                  </div>

                  {(canUpdateSponsors || canDeleteSponsors) && (
                    <div className="flex items-center gap-1 shrink-0">
                      {canUpdateSponsors && (
                        <Button
                          type="button"
                          variant="ghost"
                          size="icon"
                          aria-label={`Edit ${sp.name}`}
                          className="h-7 w-7 text-[var(--ink-tertiary)] hover:text-[var(--ink-primary)]"
                          onClick={() => {
                            setEditing(sp);
                            setDialogOpen(true);
                          }}
                        >
                          <Edit2 className="h-3.5 w-3.5" />
                        </Button>
                      )}
                      {canDeleteSponsors && (
                        <Button
                          type="button"
                          variant="ghost"
                          size="icon"
                          aria-label={`Delete ${sp.name}`}
                          className="h-7 w-7 text-[var(--ink-tertiary)] hover:text-[var(--color-coral)] hover:bg-[var(--color-coral-dim)]"
                          onClick={() => setDeleting(sp)}
                        >
                          <Trash2 className="h-3.5 w-3.5" />
                        </Button>
                      )}
                    </div>
                  )}
                </div>

                {sp.website_url && (
                  <div className="pt-3 border-t border-[var(--card-line)]">
                    <a
                      href={sp.website_url}
                      target="_blank"
                      rel="noreferrer"
                      className="inline-flex items-center gap-1.5 text-xs text-[var(--color-blue)] hover:underline truncate max-w-full"
                    >
                      <ExternalLink className="h-3 w-3 shrink-0" />
                      <span className="truncate">{sp.website_url}</span>
                    </a>
                  </div>
                )}
              </div>
            );
          })}
        </div>
      )}

      <SponsorFormDialog
        open={dialogOpen}
        sponsor={editing}
        onClose={() => setDialogOpen(false)}
        onSubmit={handleSave}
        isPending={isSaving}
      />

      <Dialog
        open={Boolean(deleting)}
        onClose={() => {
          if (!deleteSponsor.isPending) setDeleting(null);
        }}
        title="Delete Sponsor?"
        description={
          deleting
            ? `Remove "${deleting.name}" from this fest and unlink it from any events.`
            : ""
        }
        footer={
          <div className="flex justify-end gap-2">
            <Button
              type="button"
              variant="outline"
              size="sm"
              onClick={() => setDeleting(null)}
              disabled={deleteSponsor.isPending}
            >
              Cancel
            </Button>
            <Button
              type="button"
              variant="destructive"
              size="sm"
              isLoading={deleteSponsor.isPending}
              onClick={() => void handleDelete()}
            >
              Delete sponsor
            </Button>
          </div>
        }
      >
        <p className="text-xs text-[var(--ink-secondary)]">
          This action cannot be undone.
        </p>
      </Dialog>
    </div>
  );
}
