import type { AuditLogFilter } from "@/types/fests";

export const FESTS_QUERY_KEYS = {
  all: ["fests"] as const,
  mine: () => ["fests", "mine"] as const,
  detail: (slug: string) => ["fests", "detail", slug] as const,
  checkSlug: (slug: string) => ["fests", "check-slug", slug] as const,
  permissions: (slug: string) => ["fests", "permissions", slug] as const,
  roles: (slug: string) => ["fests", "roles", slug] as const,
  groups: (slug: string) => ["fests", "groups", slug] as const,
  members: (slug: string) => ["fests", "members", slug] as const,
  auditLogs: (slug: string, filter?: AuditLogFilter) =>
    ["fests", "audit-logs", slug, filter ?? {}] as const,
};
