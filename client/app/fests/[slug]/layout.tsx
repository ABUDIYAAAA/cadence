import React from "react";
import WorkspaceLayoutClient from "./workspace-layout-client";

export const instant = false;

export default function FestWorkspaceLayout({
  children,
}: {
  children: React.ReactNode;
}) {
  return <WorkspaceLayoutClient>{children}</WorkspaceLayoutClient>;
}
