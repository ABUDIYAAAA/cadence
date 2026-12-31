"use client";

import React, { useEffect } from "react";
import { useRouter } from "next/navigation";
import { useAuth } from "@/providers/auth-provider";
import { AdminTablePageSkeleton } from "@/components/ui/skeleton";

export default function FestsLayoutClient({
  children,
}: {
  children: React.ReactNode;
}) {
  const router = useRouter();
  const { isAuthenticated, isLoading } = useAuth();

  useEffect(() => {
    if (!isLoading && !isAuthenticated) {
      router.replace("/login?redirect=%2Ffests");
    }
  }, [isLoading, isAuthenticated, router]);

  if (isLoading || !isAuthenticated) {
    return (
      <div className="mx-auto w-full max-w-5xl px-5 sm:px-8 py-8 sm:py-10 font-sans">
        <AdminTablePageSkeleton />
      </div>
    );
  }

  return (
    <div className="mx-auto w-full max-w-5xl px-5 sm:px-8 py-8 sm:py-10">
      {children}
    </div>
  );
}
