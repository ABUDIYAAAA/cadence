"use client";

import React from "react";
import Link from "next/link";
import { ArrowLeft, FileText, Shield, Users } from "lucide-react";
import { useFestWorkspace } from "@/providers/fest-workspace-provider";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";

export default function WorkspacePageClient() {
  const {
    slug,
    fest,
    isOwner,
    isOrganiser,
    groups,
    canReadMembers,
    canReadRoles,
    canReadAuditLogs,
  } = useFestWorkspace();

  const roleLabel = isOwner
    ? "Owner"
    : isOrganiser
      ? "Organiser"
      : groups[0] || "Member";

  return (
    <div className="mx-auto max-w-2xl py-6 font-sans">
      <Card>
        <CardHeader>
          <div className="flex flex-wrap items-center gap-2">
            <CardTitle className="text-lg font-bold tracking-tight text-[var(--ink-primary)]">
              {fest?.name || slug}
            </CardTitle>
            <Badge
              variant={isOwner ? "blue" : isOrganiser ? "emerald" : "subtle"}
              size="sm"
              className="capitalize"
            >
              {roleLabel}
            </Badge>
          </div>
          <CardDescription className="text-xs text-[var(--ink-secondary)]">
            Workspace <span className="font-mono">{slug}</span> is connected.
            More modules will be wired up here as backend endpoints land.
          </CardDescription>
        </CardHeader>
        <CardContent className="flex flex-wrap items-center gap-2">
          {canReadMembers && (
            <Link href={`/fests/${encodeURIComponent(slug)}/members`}>
              <Button variant="primary" size="sm" className="gap-1.5 text-xs">
                <Users className="h-3.5 w-3.5" />
                <span>Members</span>
              </Button>
            </Link>
          )}
          {canReadRoles && (
            <Link href={`/fests/${encodeURIComponent(slug)}/roles`}>
              <Button variant="outline" size="sm" className="gap-1.5 text-xs">
                <Shield className="h-3.5 w-3.5" />
                <span>Roles</span>
              </Button>
            </Link>
          )}
          {canReadAuditLogs && (
            <Link href={`/fests/${encodeURIComponent(slug)}/audit`}>
              <Button variant="outline" size="sm" className="gap-1.5 text-xs">
                <FileText className="h-3.5 w-3.5" />
                <span>Audit Logs</span>
              </Button>
            </Link>
          )}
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
