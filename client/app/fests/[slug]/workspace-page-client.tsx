"use client";

import React from "react";
import Link from "next/link";
import { useParams } from "next/navigation";
import { ArrowLeft } from "lucide-react";
import { Button } from "@/components/ui/button";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";

export default function WorkspacePageClient() {
  const params = useParams<{ slug: string }>();
  const slug = typeof params?.slug === "string" ? params.slug : "";

  return (
    <div className="mx-auto max-w-2xl px-4 py-12 font-sans">
      <Card>
        <CardHeader>
          <CardTitle className="text-lg font-bold tracking-tight text-[var(--ink-primary)]">
            Workspace: <span className="font-mono">{slug}</span>
          </CardTitle>
          <CardDescription className="text-xs text-[var(--ink-secondary)]">
            Workspace route is connected. Dashboard modules will be wired up here next.
          </CardDescription>
        </CardHeader>
        <CardContent>
          <Link href="/fests">
            <Button variant="outline" size="sm" className="gap-1.5 text-xs">
              <ArrowLeft className="h-3.5 w-3.5" />
              <span>Back to My Fests</span>
            </Button>
          </Link>
        </CardContent>
      </Card>
    </div>
  );
}
