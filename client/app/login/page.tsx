"use client";

import React, { Suspense, useEffect, useState } from "react";
import { useRouter, useSearchParams } from "next/navigation";
import { useAuth } from "@/providers/auth-provider";
import { authService } from "@/services/auth.service";
import { getTenantScope } from "@/lib/api-client";
import { getAuthenticatedHomeRoute } from "@/lib/auth-routes";
import { getOAuthErrorMessage } from "@/lib/oauth-callback";
import { Button } from "@/components/ui/button";
import {
  Card,
  CardContent,
  CardDescription,
  CardFooter,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import { SkeletonCard } from "@/components/ui/skeleton";
import { Alert } from "@/components/ui/alert";

function LoginContent() {
  const router = useRouter();
  const searchParams = useSearchParams();
  const { user, isAuthenticated, isLoading } = useAuth();
  const [isRedirecting, setIsRedirecting] = useState(false);

  const errorCode = searchParams.get("error");
  const redirectParam = searchParams.get("redirect");
  const errorMessage = errorCode ? getOAuthErrorMessage(errorCode) : null;

  useEffect(() => {
    if (!isLoading && isAuthenticated && user) {
      const { eventSlug } = getTenantScope();
      router.replace(getAuthenticatedHomeRoute(user, eventSlug));
    }
  }, [isLoading, isAuthenticated, user, router]);

  const handleSignIn = () => {
    setIsRedirecting(true);
    window.location.assign(authService.getLoginUrl(redirectParam));
  };

  if (isLoading || (isAuthenticated && user)) {
    return (
      <div className="flex min-h-[calc(100vh-3.5rem)] items-center justify-center p-4 font-sans">
        <div className="w-full max-w-md">
          <SkeletonCard />
        </div>
      </div>
    );
  }

  return (
    <div className="flex min-h-[calc(100vh-3.5rem)] items-center justify-center p-4 font-sans">
      <div className="w-full max-w-md">
        <Card>
          <CardHeader className="pb-4">
            <CardTitle className="text-xl font-bold tracking-tight text-[var(--ink-primary)]">
              Sign in
            </CardTitle>
            <CardDescription className="text-xs text-[var(--ink-secondary)] mt-1">
              Sign in to access Cadence.
            </CardDescription>
            <p className="text-xs text-[var(--ink-secondary)] mt-3 rounded-[10px] border border-[var(--card-line)] bg-[var(--card-solid-subtle)] p-2.5">
              Sign in with the email address registered by your event organizer. After signing in, you&apos;ll select which event to enter.
            </p>
          </CardHeader>

          <CardContent className="space-y-4">
            {errorMessage && (
              <Alert variant="error" title="Sign in failed">
                {errorMessage}
              </Alert>
            )}
          </CardContent>

          <CardFooter className="flex flex-col gap-3 pt-1">
            <Button
              type="button"
              variant="primary"
              className="w-full h-11 text-sm font-semibold"
              isLoading={isRedirecting}
              onClick={handleSignIn}
            >
              <span>Sign in</span>
            </Button>
          </CardFooter>
        </Card>
      </div>
    </div>
  );
}

export default function LoginPage() {
  return (
    <Suspense
      fallback={
        <div className="flex min-h-[calc(100vh-3.5rem)] items-center justify-center p-4 font-sans">
          <div className="w-full max-w-md">
            <SkeletonCard />
          </div>
        </div>
      }
    >
      <LoginContent />
    </Suspense>
  );
}
