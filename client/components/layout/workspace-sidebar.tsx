"use client";

import React, { useEffect, useMemo, useRef, useState } from "react";
import Link from "next/link";
import { usePathname } from "next/navigation";
import {
  Calendar,
  ChevronUp,
  LayoutDashboard,
  LogOut,
  Users,
  X,
} from "lucide-react";
import { useAuth } from "@/providers/auth-provider";
import { useFestWorkspace } from "@/providers/fest-workspace-provider";
import { useToast } from "@/providers/toast-provider";
import { cn } from "@/lib/utils";

interface NavItem {
  label: string;
  href: string;
  icon: React.ComponentType<{ className?: string }>;
}

interface NavGroup {
  label?: string;
  items: NavItem[];
}

const ITEM_H = 44;
const ITEM_GAP = 4;
const GROUP_HEADER_H = 28;
const GROUP_GAP = 8;
const EASE_DRAWER = "ease-[cubic-bezier(0.32,0.72,0,1)]";

function NavList({
  groups,
  activeHref,
  pinned,
  onNavigate,
}: {
  groups: NavGroup[];
  activeHref: string | null;
  pinned?: boolean;
  onNavigate?: () => void;
}) {
  const labelCls = cn(
    "whitespace-nowrap text-[13px] transition-opacity duration-200 motion-reduce:transition-none",
    pinned
      ? "opacity-100"
      : "opacity-0 group-hover/rail:opacity-100 group-has-[:focus-visible]/rail:opacity-100"
  );

  let cursorY = 0;
  let activeY: number | null = null;
  for (let g = 0; g < groups.length; g++) {
    if (g > 0) cursorY += GROUP_GAP;
    if (groups[g].label) cursorY += GROUP_HEADER_H;
    for (let i = 0; i < groups[g].items.length; i++) {
      if (groups[g].items[i].href === activeHref) {
        activeY = cursorY;
      }
      cursorY += ITEM_H + (i < groups[g].items.length - 1 ? ITEM_GAP : 0);
    }
  }

  return (
    <nav className="relative flex flex-col" aria-label="Workspace navigation">
      {/* Gliding active indicator */}
      <span
        aria-hidden="true"
        className={cn(
          "absolute left-0 top-0 w-full rounded-[14px] bg-[var(--color-dark)] shadow-[0_6px_16px_-6px_rgba(10,14,24,0.45)]",
          "transition-[transform,opacity] duration-300 motion-reduce:transition-none",
          EASE_DRAWER,
          activeY === null ? "opacity-0" : "opacity-100"
        )}
        style={{
          height: ITEM_H,
          transform: `translateY(${activeY ?? 0}px)`,
        }}
      />

      {groups.map((group, groupIdx) => (
        <div
          key={group.label ?? `group-${groupIdx}`}
          style={groupIdx > 0 ? { marginTop: GROUP_GAP } : undefined}
        >
          {group.label && (
            <div
              className="relative flex items-center"
              style={{ height: GROUP_HEADER_H }}
            >
              {!pinned && (
                <span
                  aria-hidden="true"
                  className="absolute left-1/2 -translate-x-1/2 h-px w-6 bg-[var(--card-line)] transition-opacity duration-200 opacity-100 group-hover/rail:opacity-0 group-has-[:focus-visible]/rail:opacity-0 motion-reduce:transition-none"
                />
              )}
              <span
                className={cn(
                  "px-3 text-[11px] font-semibold uppercase tracking-wider text-[var(--ink-tertiary)] whitespace-nowrap transition-opacity duration-200 motion-reduce:transition-none",
                  pinned
                    ? "opacity-100"
                    : "opacity-0 group-hover/rail:opacity-100 group-has-[:focus-visible]/rail:opacity-100"
                )}
              >
                {group.label}
              </span>
            </div>
          )}

          <div className="flex flex-col" style={{ gap: ITEM_GAP }}>
            {group.items.map((item) => {
              const active = item.href === activeHref;
              const Icon = item.icon;
              return (
                <Link
                  key={item.href}
                  href={item.href}
                  onClick={onNavigate}
                  aria-current={active ? "page" : undefined}
                  className={cn(
                    "relative z-10 flex items-center rounded-[14px] outline-none",
                    "focus-visible:ring-2 focus-visible:ring-[var(--color-blue)] focus-visible:ring-offset-0",
                    "transition-[color,background-color,transform] duration-150 active:scale-[0.97]",
                    active
                      ? "text-[var(--ink-inverse)]"
                      : "text-[var(--ink-secondary)] hover:text-[var(--ink-primary)] hover:bg-[var(--card-solid-subtle)]"
                  )}
                  style={{ height: ITEM_H }}
                >
                  <span
                    className="grid place-items-center shrink-0"
                    style={{ width: ITEM_H, height: ITEM_H }}
                  >
                    <Icon className="h-[18px] w-[18px]" />
                  </span>
                  <span
                    className={cn(
                      labelCls,
                      active ? "font-semibold" : "font-medium"
                    )}
                  >
                    {item.label}
                  </span>
                </Link>
              );
            })}
          </div>
        </div>
      ))}
    </nav>
  );
}

function UserChip({
  name,
  roleLabel,
  pinned,
  onOpenChange,
  onNavigate,
}: {
  name: string;
  roleLabel: string;
  pinned?: boolean;
  onOpenChange?: (open: boolean) => void;
  onNavigate?: () => void;
}) {
  const { logout } = useAuth();
  const toast = useToast();

  const [menuOpen, setMenuOpen] = useState(false);
  const [isLoggingOut, setIsLoggingOut] = useState(false);
  const containerRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    onOpenChange?.(menuOpen);
  }, [menuOpen, onOpenChange]);

  useEffect(() => {
    if (!menuOpen) return;
    const handleClickOutside = (event: MouseEvent) => {
      if (
        containerRef.current &&
        !containerRef.current.contains(event.target as Node)
      ) {
        setMenuOpen(false);
      }
    };
    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") setMenuOpen(false);
    };
    document.addEventListener("mousedown", handleClickOutside);
    document.addEventListener("keydown", handleKeyDown);
    return () => {
      document.removeEventListener("mousedown", handleClickOutside);
      document.removeEventListener("keydown", handleKeyDown);
    };
  }, [menuOpen]);

  const initials = name
    ? name
        .split(" ")
        .map((n) => n[0])
        .join("")
        .slice(0, 2)
        .toUpperCase()
    : "CD";

  const labelCls = cn(
    "transition-opacity duration-200 motion-reduce:transition-none",
    pinned
      ? "opacity-100"
      : "opacity-0 group-hover/rail:opacity-100 group-has-[:focus-visible]/rail:opacity-100"
  );

  const handleLogout = async () => {
    setIsLoggingOut(true);
    try {
      await logout();
      setMenuOpen(false);
      toast.info("You have been signed out.", "Session Ended");
    } finally {
      setIsLoggingOut(false);
    }
  };

  return (
    <div
      ref={containerRef}
      className="relative mt-auto pt-3 border-t border-[var(--card-line)]"
    >
      {menuOpen && (
        <div className="absolute bottom-full left-0 right-0 mb-2 rounded-[12px] border border-[var(--card-line)] bg-[var(--card-solid)] shadow-[var(--shadow-container)] p-1.5 text-[var(--ink-primary)] font-sans z-50 animate-in fade-in-0 zoom-in-95 duration-150">
          <Link
            href="/fests"
            onClick={() => {
              setMenuOpen(false);
              onNavigate?.();
            }}
            className="flex items-center gap-2 px-2.5 py-2 text-xs rounded-[8px] hover:bg-[var(--card-solid-subtle)] transition-colors font-medium text-[var(--ink-primary)]"
          >
            <Calendar className="h-3.5 w-3.5 text-[var(--ink-secondary)]" />
            <span>Switch fest</span>
          </Link>

          <div className="mt-1 pt-1 border-t border-[var(--card-line)]">
            <button
              type="button"
              onClick={() => void handleLogout()}
              disabled={isLoggingOut}
              className="w-full flex items-center gap-2 px-2.5 py-2 text-xs rounded-[8px] text-[var(--color-coral)] hover:bg-[var(--color-coral-dim)] transition-colors cursor-pointer font-medium disabled:opacity-50"
            >
              <LogOut className="h-3.5 w-3.5" />
              <span>{isLoggingOut ? "Signing out..." : "Log out"}</span>
            </button>
          </div>
        </div>
      )}

      <button
        type="button"
        onClick={() => setMenuOpen((prev) => !prev)}
        aria-expanded={menuOpen}
        aria-label="Account menu"
        className="flex w-full items-center gap-2.5 rounded-[12px] p-1 hover:bg-[var(--card-solid-subtle)] transition-colors cursor-pointer text-left"
      >
        <div className="flex h-9 w-9 shrink-0 items-center justify-center rounded-[10px] border border-[var(--card-line)] bg-[var(--card-solid-subtle)] text-xs font-semibold text-[var(--ink-primary)] select-none">
          {initials}
        </div>
        <div className={cn("min-w-0 flex-1 overflow-hidden", labelCls)}>
          <p className="text-xs font-semibold text-[var(--ink-primary)] truncate">
            {name}
          </p>
          <p className="text-[11px] text-[var(--ink-secondary)] capitalize truncate">
            {roleLabel}
          </p>
        </div>
        <ChevronUp
          className={cn(
            "h-3.5 w-3.5 shrink-0 text-[var(--ink-tertiary)] transition-transform duration-150 mr-1",
            labelCls,
            menuOpen ? "rotate-180" : ""
          )}
        />
      </button>
    </div>
  );
}

export function WorkspaceSidebar() {
  const pathname = usePathname();
  const { user } = useAuth();
  const { slug, fest, isOwner, isOrganiser, groups, canManageMembers } =
    useFestWorkspace();

  const [mobileOpen, setMobileOpen] = useState(false);
  const [chipMenuOpen, setChipMenuOpen] = useState(false);

  useEffect(() => {
    const toggle = () => setMobileOpen((prev) => !prev);
    window.addEventListener("cadence:toggle-sidebar", toggle);
    return () => window.removeEventListener("cadence:toggle-sidebar", toggle);
  }, []);

  useEffect(() => {
    if (!mobileOpen) return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") setMobileOpen(false);
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [mobileOpen]);

  const baseHref = `/fests/${encodeURIComponent(slug)}`;

  const navGroups = useMemo<NavGroup[]>(() => {
    const primaryItems: NavItem[] = [
      {
        label: "Overview",
        href: baseHref,
        icon: LayoutDashboard,
      },
    ];

    if (canManageMembers) {
      primaryItems.push({
        label: "Members",
        href: `${baseHref}/members`,
        icon: Users,
      });
    }

    return [
      {
        label: "Workspace",
        items: primaryItems,
      },
    ];
  }, [baseHref, canManageMembers]);

  const activeHref = useMemo(() => {
    const allItems = navGroups.flatMap((g) => g.items);
    const exact = allItems.find((item) => pathname === item.href);
    if (exact) return exact.href;
    const prefix = allItems
      .filter((item) => item.href !== baseHref && pathname.startsWith(item.href))
      .sort((a, b) => b.href.length - a.href.length)[0];
    return prefix?.href ?? (pathname === baseHref ? baseHref : null);
  }, [navGroups, pathname, baseHref]);

  const roleLabel = isOwner
    ? "Owner"
    : isOrganiser
      ? "Organiser"
      : groups[0] || "Member";

  return (
    <>
      {/* Desktop hover-expanding rail */}
      <aside className="hidden md:block shrink-0 w-[68px] relative z-30">
        <div
          className={cn(
            "group/rail fixed top-14 left-0 bottom-0 flex flex-col border-r border-[var(--card-line)] bg-[var(--surface-panel)] px-3 py-4 overflow-hidden transition-[width,box-shadow] duration-250",
            EASE_DRAWER,
            chipMenuOpen
              ? "w-60 shadow-[var(--shadow-container)]"
              : "w-[68px] hover:w-60 hover:shadow-[var(--shadow-container)] focus-within:w-60 focus-within:shadow-[var(--shadow-container)]"
          )}
        >
          <div className="flex-1 overflow-y-auto overflow-x-hidden">
            <NavList
              groups={navGroups}
              activeHref={activeHref}
              pinned={chipMenuOpen}
            />
          </div>

          {user && (
            <UserChip
              name={user.name}
              roleLabel={roleLabel}
              pinned={chipMenuOpen}
              onOpenChange={setChipMenuOpen}
            />
          )}
        </div>
      </aside>

      {/* Mobile slide-over drawer */}
      {mobileOpen && (
        <div className="fixed inset-0 z-50 md:hidden">
          <div
            className="fixed inset-0 bg-black/40 backdrop-blur-xs"
            onClick={() => setMobileOpen(false)}
            aria-hidden="true"
          />
          <aside className="fixed inset-y-0 left-0 w-72 max-w-[85vw] flex flex-col border-r border-[var(--card-line)] bg-[var(--surface-panel)] p-4 shadow-[var(--shadow-container)]">
            <div className="flex items-center justify-between pb-3 mb-3 border-b border-[var(--card-line)]">
              <div className="min-w-0">
                <p className="text-sm font-bold text-[var(--ink-primary)] truncate">
                  {fest?.name || slug}
                </p>
                <p className="text-[11px] font-mono text-[var(--ink-tertiary)] truncate">
                  {slug}
                </p>
              </div>
              <button
                type="button"
                onClick={() => setMobileOpen(false)}
                aria-label="Close navigation menu"
                className="flex h-8 w-8 items-center justify-center rounded-[8px] border border-[var(--card-line)] bg-[var(--card-solid-subtle)] text-[var(--ink-secondary)] hover:text-[var(--ink-primary)] cursor-pointer"
              >
                <X className="h-4 w-4" />
              </button>
            </div>

            <div className="flex-1 overflow-y-auto">
              <NavList
                groups={navGroups}
                activeHref={activeHref}
                pinned
                onNavigate={() => setMobileOpen(false)}
              />
            </div>

            {user && (
              <UserChip
                name={user.name}
                roleLabel={roleLabel}
                pinned
                onNavigate={() => setMobileOpen(false)}
              />
            )}
          </aside>
        </div>
      )}
    </>
  );
}
