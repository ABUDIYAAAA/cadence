"use client";

import React from "react";

export function AppShell({ children }: { children: React.ReactNode }) {
  return <main className="flex-1 min-h-[calc(100vh-3.5rem)]">{children}</main>;
}
