"use client";

import React, { useEffect } from "react";
import Link from "next/link";
import { useRouter } from "next/navigation";
import { ArrowLeft } from "lucide-react";
import { useFestWorkspace } from "@/providers/fest-workspace-provider";
import { Button } from "@/components/ui/button";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import { SkeletonCard } from "@/components/ui/skeleton";

export default function WorkspacePageClient() {
  const router = useRouter();
  const { slug, fest, isLoading, canReadMembers } = useFestWorkspace();

  useEffect(() => {
    if (!isLoading && canReadMembers) {
      router.replace(`/fests/${encodeURIComponent(slug)}/members`);
    }
  }, [isLoading, canReadMembers, slug, router]);

  if (isLoading || canReadMembers) {
    return (
      <div className="mx-auto max-w-2xl py-6 font-sans">
        <SkeletonCard />
      </div>
    );
  }

  return (
    <div className="mx-auto max-w-md py-10 font-sans">
      <Card>
        <CardHeader>
          <CardTitle className="text-base font-semibold tracking-tight text-[var(--ink-primary)]">
            {fest?.name || slug}
          </CardTitle>
          <CardDescription className="text-xs text-[var(--ink-secondary)]">
            You don&apos;t have access to view members in this workspace.
          </CardDescription>
        </CardHeader>
        <CardContent>
          <Link href="/fests">
            <Button variant="outline" size="sm" className="gap-1.5 text-xs">
              <ArrowLeft className="h-3.5 w-3.5" />
              <span>All My Fests</span>
            </Button>
          </Link>
        </CardContent>
      </Card>
    </div>
  );
}
