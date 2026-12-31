"use client";

import React, {
  useState,
  useRef,
  useEffect,
  useMemo,
  useSyncExternalStore,
} from "react";
import Link from "next/link";
import { usePathname, useRouter } from "next/navigation";
import {
  LogOut,
  Sun,
  Moon,
  Calendar,
  Menu,
  ChevronDown,
  Check,
} from "lucide-react";
import { useAuth } from "@/providers/auth-provider";
import { useRealtimeTopic } from "@/providers/realtime-provider";
import { useToast } from "@/providers/toast-provider";
import type { PresencePayload } from "@/types/realtime";
import { useMyFests } from "@/hooks/fests/use-fests";
import { getPostAuthRoute, getWorkspaceRoute } from "@/lib/oauth-callback";
import { Button } from "@/components/ui/button";
import { LiveNotificationBell } from "@/components/notifications/live-notification-bell";

const emptySubscribe = () => () => {};

function getWorkspaceSlugFromPathname(pathname: string): string | null {
  const match = pathname.match(/^\/fests\/([^/]+)(?:\/|$)/);
  if (!match) return null;
  try {
    return decodeURIComponent(match[1]);
  } catch {
    return match[1];
  }
}

export function Navbar() {
  const pathname = usePathname();
  const router = useRouter();
  const {
    user,
    isAuthenticated,
    resolvedTheme,
    toggleTheme,
    setCurrentWorkspace,
    logout,
  } = useAuth();
  const toast = useToast();

  const workspaceSlug = useMemo(
    () => getWorkspaceSlugFromPathname(pathname),
    [pathname]
  );
  const inWorkspace = Boolean(workspaceSlug);

  const { data: myFests = [] } = useMyFests({
    enabled: isAuthenticated && inWorkspace,
  });

  const activeFest = useMemo(
    () => myFests.find((f) => f.slug === workspaceSlug) ?? null,
    [myFests, workspaceSlug]
  );

  const [onlineByFest, setOnlineByFest] = useState<Record<string, number>>({});
  const festTopic = activeFest ? `fest:${activeFest.id}` : null;

  useRealtimeTopic(festTopic, (env) => {
    if (
      (env.type === "subscribed" || env.type === "presence.update") &&
      env.payload &&
      activeFest
    ) {
      const payload = env.payload as PresencePayload;
      if (typeof payload.online_count === "number") {
        setOnlineByFest((prev) => ({
          ...prev,
          [activeFest.id]: payload.online_count,
        }));
      }
    }
  });

  const onlineCount = activeFest ? onlineByFest[activeFest.id] : undefined;

  const [isLoggingOut, setIsLoggingOut] = useState(false);
  const [dropdownOpen, setDropdownOpen] = useState(false);
  const [switcherOpen, setSwitcherOpen] = useState(false);
  const isMounted = useSyncExternalStore(
    emptySubscribe,
    () => true,
    () => false
  );
  const dropdownRef = useRef<HTMLDivElement>(null);
  const switcherRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    if (!dropdownOpen) return;
    const handleClickOutside = (event: MouseEvent) => {
      if (
        dropdownRef.current &&
        !dropdownRef.current.contains(event.target as Node)
      ) {
        setDropdownOpen(false);
      }
    };
    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") setDropdownOpen(false);
    };
    document.addEventListener("mousedown", handleClickOutside);
    document.addEventListener("keydown", handleKeyDown);
    return () => {
      document.removeEventListener("mousedown", handleClickOutside);
      document.removeEventListener("keydown", handleKeyDown);
    };
  }, [dropdownOpen]);

  useEffect(() => {
    if (!switcherOpen) return;
    const handleClickOutside = (event: MouseEvent) => {
      if (
        switcherRef.current &&
        !switcherRef.current.contains(event.target as Node)
      ) {
        setSwitcherOpen(false);
      }
    };
    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") setSwitcherOpen(false);
    };
    document.addEventListener("mousedown", handleClickOutside);
    document.addEventListener("keydown", handleKeyDown);
    return () => {
      document.removeEventListener("mousedown", handleClickOutside);
      document.removeEventListener("keydown", handleKeyDown);
    };
  }, [switcherOpen]);

  const handleLogout = async () => {
    setIsLoggingOut(true);
    try {
      await logout();
      setDropdownOpen(false);
      toast.info("You have been signed out.", "Session Ended");
    } finally {
      setIsLoggingOut(false);
    }
  };

  const handleSwitchFest = async (nextSlug: string) => {
    setSwitcherOpen(false);
    if (nextSlug === workspaceSlug) return;
    try {
      await setCurrentWorkspace(nextSlug);
    } catch {
      // Non-blocking
    }
    router.push(getWorkspaceRoute(nextSlug));
  };

  const homeHref = isAuthenticated && user ? getPostAuthRoute(user) : "/login";

  const initials = user?.name
    ? user.name
        .split(" ")
        .map((n) => n[0])
        .join("")
        .slice(0, 2)
        .toUpperCase()
    : "CD";

  const hasSidebar = isAuthenticated && inWorkspace && Boolean(activeFest);

  return (
    <header className="app-header font-sans transition-colors duration-200">
      <div className="mx-auto flex h-12 max-w-7xl items-center justify-between gap-2 px-4 sm:px-5">
        {/* Left: Mobile Sidebar Trigger, Brand & Fest Switcher */}
        <div className="flex items-center gap-2 min-w-0">
          {hasSidebar && (
            <button
              type="button"
              onClick={() =>
                window.dispatchEvent(new CustomEvent("cadence:toggle-sidebar"))
              }
              aria-label="Toggle navigation menu"
              className="md:hidden flex items-center justify-center h-7 w-7 shrink-0 rounded-[6px] text-[var(--ink-secondary)] hover:text-[var(--ink-primary)] hover:bg-[var(--card-solid-subtle)] active:scale-95 transition-colors cursor-pointer"
            >
              <Menu className="h-4 w-4" />
            </button>
          )}

          <Link
            href={homeHref}
            className="flex items-center text-decoration-none select-none shrink-0"
          >
            <span className="text-sm font-semibold tracking-tight text-[var(--ink-primary)]">
              Cadence
            </span>
          </Link>

          {hasSidebar && activeFest && (
            <div className="flex items-center gap-1 min-w-0 pl-2 border-l border-[var(--card-line)]">
              <div className="relative" ref={switcherRef}>
                <button
                  type="button"
                  onClick={() => setSwitcherOpen((prev) => !prev)}
                  aria-haspopup="listbox"
                  aria-expanded={switcherOpen}
                  aria-label="Switch fest"
                  className="inline-flex items-center gap-1.5 h-7 px-2 rounded-[6px] text-xs font-semibold text-[var(--ink-primary)] hover:bg-[var(--card-solid-subtle)] transition-colors cursor-pointer max-w-[200px]"
                >
                  <span className="truncate">{activeFest.name}</span>
                  <ChevronDown
                    className={`h-3.5 w-3.5 shrink-0 text-[var(--ink-tertiary)] transition-transform duration-150 ${
                      switcherOpen ? "rotate-180" : ""
                    }`}
                  />
                </button>

                {switcherOpen && (
                  <div
                    role="listbox"
                    aria-label="Switch fest"
                    className="absolute left-0 mt-1.5 w-60 rounded-[12px] border border-[var(--card-line)] bg-[var(--card-solid)] shadow-[var(--shadow-container)] z-50 p-1.5 max-h-72 overflow-y-auto animate-in fade-in-0 zoom-in-95 duration-150"
                  >
                    <div className="px-2.5 py-1 text-[11px] font-medium text-[var(--ink-tertiary)]">
                      Switch fest
                    </div>
                    <div className="space-y-0.5">
                      {myFests.map((item) => {
                        const active = item.slug === workspaceSlug;
                        return (
                          <button
                            key={item.id}
                            type="button"
                            role="option"
                            aria-selected={active}
                            onClick={() => void handleSwitchFest(item.slug)}
                            className={`w-full flex items-center justify-between gap-2 px-2.5 py-2 text-xs rounded-[8px] text-left transition-colors cursor-pointer ${
                              active
                                ? "bg-[var(--card-solid-subtle)] font-semibold text-[var(--ink-primary)]"
                                : "text-[var(--ink-secondary)] hover:bg-[var(--card-solid-subtle)] hover:text-[var(--ink-primary)]"
                            }`}
                          >
                            <span className="truncate">{item.name}</span>
                            {active && (
                              <Check className="h-3.5 w-3.5 shrink-0 text-[var(--color-blue)]" />
                            )}
                          </button>
                        );
                      })}
                    </div>
                    <div className="mt-1 pt-1 border-t border-[var(--card-line)]">
                      <Link
                        href="/fests"
                        onClick={() => setSwitcherOpen(false)}
                        className="flex items-center gap-2 px-2.5 py-2 text-xs rounded-[8px] text-[var(--ink-secondary)] hover:bg-[var(--card-solid-subtle)] hover:text-[var(--ink-primary)] transition-colors font-medium"
                      >
                        <Calendar className="h-3.5 w-3.5" />
                        <span>All my fests</span>
                      </Link>
                    </div>
                  </div>
                )}
              </div>
              {onlineCount !== undefined && onlineCount > 0 && (
                <span
                  title={`${onlineCount} ${onlineCount === 1 ? "person" : "people"} online in ${activeFest.name}`}
                  className="hidden sm:inline-flex items-center gap-1.5 rounded-full border border-[var(--card-line)] bg-[var(--card-solid-subtle)] px-2 py-0.5 text-[11px] font-medium tabular-nums text-[var(--ink-secondary)]"
                >
                  <span className="h-1.5 w-1.5 rounded-full bg-[var(--color-emerald)]" />
                  <span>{onlineCount} online</span>
                </span>
              )}
            </div>
          )}
        </div>

        {/* Right Section: Notifications, Theme Switcher & User Avatar */}
        <div className="flex items-center gap-1.5 shrink-0">
          <LiveNotificationBell />
          <button
            type="button"
            onClick={() => void toggleTheme()}
            aria-label="Toggle light/dark theme"
            className="flex h-7 w-7 items-center justify-center rounded-[6px] text-[var(--ink-secondary)] hover:text-[var(--ink-primary)] hover:bg-[var(--card-solid-subtle)] active:scale-95 transition-colors cursor-pointer"
          >
            {resolvedTheme === "dark" ? (
              <Sun className="h-3.5 w-3.5" />
            ) : (
              <Moon className="h-3.5 w-3.5" />
            )}
          </button>

          {isAuthenticated && user ? (
            !hasSidebar && (
              <div className="relative" ref={dropdownRef}>
                <button
                  type="button"
                  onClick={() => setDropdownOpen((prev) => !prev)}
                  aria-label="User menu"
                  aria-expanded={dropdownOpen}
                  className="flex items-center justify-center h-7 w-7 rounded-[6px] overflow-hidden bg-[var(--card-solid-subtle)] border border-[var(--card-line)] text-[var(--ink-primary)] font-semibold text-[11px] hover:border-[var(--ink-tertiary)] transition-[border-color,transform] active:scale-95 cursor-pointer select-none"
                >
                  {initials}
                </button>

                {dropdownOpen && (
                  <div className="absolute right-0 mt-2 w-64 origin-top-right rounded-[12px] border border-[var(--card-line)] bg-[var(--card-solid)] shadow-[var(--shadow-container)] z-50 animate-in fade-in-0 zoom-in-95 duration-150 p-2 text-[var(--ink-primary)] font-sans">
                    <div className="px-3 py-2 border-b border-[var(--card-line)] mb-1">
                      <p className="text-xs font-semibold text-[var(--ink-primary)] truncate">
                        {user.name}
                      </p>
                      <p className="text-[11px] text-[var(--ink-secondary)] truncate">
                        {user.email}
                      </p>
                    </div>

                    {pathname !== "/fests" && (
                      <div className="space-y-0.5 mb-1">
                        <Link
                          href="/fests"
                          onClick={() => setDropdownOpen(false)}
                          className="flex items-center gap-2 px-3 py-2 text-xs rounded-[6px] hover:bg-[var(--card-solid-subtle)] transition-colors font-medium text-[var(--ink-primary)]"
                        >
                          <Calendar className="h-3.5 w-3.5 text-[var(--ink-secondary)]" />
                          <span>My Fests</span>
                        </Link>
                      </div>
                    )}

                    <div
                      className={
                        pathname !== "/fests"
                          ? "pt-1 border-t border-[var(--card-line)]"
                          : ""
                      }
                    >
                      <button
                        type="button"
                        onClick={handleLogout}
                        disabled={isLoggingOut}
                        className="w-full flex items-center justify-between px-3 py-2 text-xs rounded-[6px] text-[var(--color-coral)] hover:bg-[var(--color-coral-dim)] transition-colors cursor-pointer font-medium disabled:opacity-50"
                      >
                        <span className="flex items-center gap-2">
                          <LogOut className="h-3.5 w-3.5" />
                          <span>
                            {isLoggingOut ? "Signing out..." : "Log out"}
                          </span>
                        </span>
                        <span className="text-[10px] uppercase opacity-60">
                          ESC
                        </span>
                      </button>
                    </div>
                  </div>
                )}
              </div>
            )
          ) : isMounted &&
            pathname !== "/login" &&
            pathname !== "/auth/login" &&
            pathname !== "/auth/callback" ? (
            <Link href="/login">
              <Button variant="primary" size="sm" className="text-xs h-8">
                Sign in
              </Button>
            </Link>
          ) : null}
        </div>
      </div>
    </header>
  );
}
