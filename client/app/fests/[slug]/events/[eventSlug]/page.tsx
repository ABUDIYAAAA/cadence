import EventDetailPageClient from "./event-detail-page-client";

export const instant = false;

export default async function EventDetailPage({
  params,
}: {
  params: Promise<{ eventSlug: string }>;
}) {
  const { eventSlug } = await params;
  return <EventDetailPageClient eventSlug={decodeURIComponent(eventSlug)} />;
}
