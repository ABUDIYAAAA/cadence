"use client";

import React, { useEffect } from "react";
import Link from "next/link";
import { useParams, useRouter } from "next/navigation";
import { ArrowLeft, ShieldAlert } from "lucide-react";
import { useAuth } from "@/providers/auth-provider";
import {
  FestWorkspaceProvider,
  useFestWorkspace,
} from "@/providers/fest-workspace-provider";
import { WorkspaceSidebar } from "@/components/layout/workspace-sidebar";
import { AdminTablePageSkeleton } from "@/components/ui/skeleton";
import { Button } from "@/components/ui/button";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";

function WorkspaceGuardShell({ children }: { children: React.ReactNode }) {
  const router = useRouter();
  const { isAuthenticated, isLoading: authLoading } = useAuth();
  const { slug, fest, isLoading } = useFestWorkspace();

  useEffect(() => {
    if (!authLoading && !isAuthenticated) {
      router.replace("/login");
    }
  }, [authLoading, isAuthenticated, router]);

  if (authLoading || !isAuthenticated || isLoading) {
    return (
      <div className="mx-auto w-full max-w-5xl px-5 sm:px-8 py-8 sm:py-10 font-sans">
        <AdminTablePageSkeleton />
      </div>
    );
  }

  if (!fest) {
    return (
      <div className="mx-auto max-w-lg px-4 py-16 font-sans">
        <Card>
          <CardHeader>
            <div className="flex items-center gap-2 text-[var(--color-coral)] mb-1">
              <ShieldAlert className="h-5 w-5" />
              <span className="text-xs font-semibold uppercase tracking-wider">
                Access Denied
              </span>
            </div>
            <CardTitle className="text-lg font-bold tracking-tight text-[var(--ink-primary)]">
              Workspace unavailable
            </CardTitle>
            <CardDescription className="text-xs text-[var(--ink-secondary)]">
              You don&apos;t have access to{" "}
              <span className="font-mono text-[var(--ink-primary)]">{slug}</span>{" "}
              or this fest does not exist.
            </CardDescription>
          </CardHeader>
          <CardContent>
            <Link href="/fests">
              <Button variant="primary" size="sm" className="gap-1.5 text-xs">
                <ArrowLeft className="h-3.5 w-3.5" />
                <span>Go to My Fests</span>
              </Button>
            </Link>
          </CardContent>
        </Card>
      </div>
    );
  }

  return (
    <div className="flex min-h-[calc(100vh-3.5rem)] w-full font-sans bg-[var(--background)]">
      <WorkspaceSidebar />
      <div className="flex-1 min-w-0 px-5 sm:px-8 lg:px-10 py-6 sm:py-8">
        {children}
      </div>
    </div>
  );
}

export default function WorkspaceLayoutClient({
  children,
}: {
  children: React.ReactNode;
}) {
  const params = useParams<{ slug: string }>();
  const slug = typeof params?.slug === "string" ? params.slug : "";

  return (
    <FestWorkspaceProvider slug={slug}>
      <WorkspaceGuardShell>{children}</WorkspaceGuardShell>
    </FestWorkspaceProvider>
  );
}
