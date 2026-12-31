export const eventKeys = {
  all: (festSlug: string) => ["fests", festSlug, "events"] as const,
  list: (festSlug: string, status?: string) =>
    ["fests", festSlug, "events", "list", status ?? "all"] as const,
  detail: (festSlug: string, eventSlug: string) =>
    ["fests", festSlug, "events", "detail", eventSlug] as const,
};
