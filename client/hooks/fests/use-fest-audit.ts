"use client";

import { useQuery } from "@tanstack/react-query";
import { festsService } from "@/services/fests.service";
import type { ApiError } from "@/types/api";
import type { AuditLogFilter, AuditLogsResponse } from "@/types/fests";
import { FESTS_QUERY_KEYS } from "./query-keys";

export function useFestAuditLogs(
  slug: string | null,
  filter?: AuditLogFilter,
  options?: { enabled?: boolean }
) {
  return useQuery<AuditLogsResponse, ApiError>({
    queryKey: FESTS_QUERY_KEYS.auditLogs(slug ?? "", filter),
    queryFn: () => festsService.listAuditLogs(slug!, filter),
    enabled: Boolean(slug) && (options?.enabled ?? true),
    placeholderData: (prev) => prev,
  });
}
