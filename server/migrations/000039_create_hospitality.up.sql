-- Fest Hospitality: guest/VIP records, organiser/volunteer POCs with detailed contact info,
-- guest arrival itinerary timelines, and guest-linked budget items (merging into P&L on approval).

INSERT INTO permissions (key, category, description, default_roles) VALUES
    ('fest.hospitality.manage',     'hospitality', 'Create/manage hospitality guest records, assign POCs, and oversee itineraries & budgets', ARRAY['owner', 'organiser']),
    ('fest.hospitality.coordinate', 'hospitality', 'Serve as a guest POC and manage itineraries & budget requests for assigned guests', ARRAY['owner', 'organiser', 'volunteer'])
ON CONFLICT (key) DO NOTHING;

INSERT INTO fest_group_permissions (group_id, permission_key)
SELECT g.id, p.key
FROM fest_permission_groups g
CROSS JOIN (VALUES ('fest.hospitality.manage'), ('fest.hospitality.coordinate')) AS p(key)
WHERE g.is_system = TRUE AND g.name IN ('owner', 'organiser')
ON CONFLICT (group_id, permission_key) DO NOTHING;

INSERT INTO fest_group_permissions (group_id, permission_key)
SELECT g.id, 'fest.hospitality.coordinate'
FROM fest_permission_groups g
WHERE g.is_system = TRUE AND g.name = 'volunteer'
ON CONFLICT (group_id, permission_key) DO NOTHING;

-- 1. Guest / People Records
CREATE TABLE IF NOT EXISTS hospitality_guests (
    id             UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    fest_id        UUID NOT NULL REFERENCES fests(id) ON DELETE CASCADE,
    name           TEXT NOT NULL,
    role_title     TEXT NOT NULL DEFAULT '',
    organization   TEXT NOT NULL DEFAULT '',
    phone          TEXT NOT NULL DEFAULT '',
    email          TEXT NOT NULL DEFAULT '',
    arriving_at    TIMESTAMPTZ,
    departing_at   TIMESTAMPTZ,
    travel_mode    TEXT NOT NULL DEFAULT '',
    travel_details TEXT NOT NULL DEFAULT '',
    accommodation  TEXT NOT NULL DEFAULT '',
    notes          TEXT NOT NULL DEFAULT '',
    status         TEXT NOT NULL DEFAULT 'expected'
                   CHECK (status IN ('expected', 'arrived', 'departed', 'cancelled')),
    created_by     UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE INDEX IF NOT EXISTS idx_hospitality_guests_fest
    ON hospitality_guests (fest_id, arriving_at ASC NULLS LAST, created_at DESC);

-- 2. Assigned POCs (volunteers and above) with detailed contact info
CREATE TABLE IF NOT EXISTS hospitality_guest_pocs (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    fest_id     UUID NOT NULL REFERENCES fests(id) ON DELETE CASCADE,
    guest_id    UUID NOT NULL REFERENCES hospitality_guests(id) ON DELETE CASCADE,
    member_id   UUID NOT NULL REFERENCES fest_members(id) ON DELETE CASCADE,
    user_id     UUID REFERENCES users(id) ON DELETE SET NULL,
    phone       TEXT NOT NULL DEFAULT '',
    whatsapp    TEXT NOT NULL DEFAULT '',
    alt_phone   TEXT NOT NULL DEFAULT '',
    email       TEXT NOT NULL DEFAULT '',
    shift_notes TEXT NOT NULL DEFAULT '',
    is_primary  BOOLEAN NOT NULL DEFAULT FALSE,
    assigned_by UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE (guest_id, member_id)
);

CREATE INDEX IF NOT EXISTS idx_hospitality_guest_pocs_guest
    ON hospitality_guest_pocs (guest_id);
CREATE INDEX IF NOT EXISTS idx_hospitality_guest_pocs_user
    ON hospitality_guest_pocs (user_id)
    WHERE user_id IS NOT NULL;

-- 3. Guest Itinerary Timeline
CREATE TABLE IF NOT EXISTS hospitality_guest_timeline (
    id           UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    fest_id      UUID NOT NULL REFERENCES fests(id) ON DELETE CASCADE,
    guest_id     UUID NOT NULL REFERENCES hospitality_guests(id) ON DELETE CASCADE,
    title        TEXT NOT NULL,
    description  TEXT NOT NULL DEFAULT '',
    location     TEXT NOT NULL DEFAULT '',
    scheduled_at TIMESTAMPTZ NOT NULL,
    end_at       TIMESTAMPTZ,
    status       TEXT NOT NULL DEFAULT 'planned'
                 CHECK (status IN ('planned', 'in_progress', 'completed', 'cancelled')),
    sort_order   INT NOT NULL DEFAULT 0,
    created_by   UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE INDEX IF NOT EXISTS idx_hospitality_guest_timeline_guest
    ON hospitality_guest_timeline (guest_id, scheduled_at ASC, sort_order ASC);

-- 4. Guest-Linked Budget Items (merges into fest_pnl_entries when approved)
CREATE TABLE IF NOT EXISTS hospitality_budget_items (
    id             UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    fest_id        UUID NOT NULL REFERENCES fests(id) ON DELETE CASCADE,
    guest_id       UUID NOT NULL REFERENCES hospitality_guests(id) ON DELETE CASCADE,
    title          TEXT NOT NULL,
    entry_type     TEXT NOT NULL DEFAULT 'expense' CHECK (entry_type IN ('expense', 'income')),
    amount         NUMERIC(12,2) NOT NULL CHECK (amount >= 0),
    reason         TEXT NOT NULL DEFAULT '',
    proof_url      TEXT,
    status         TEXT NOT NULL DEFAULT 'pending_approval'
                   CHECK (status IN ('pending_approval', 'needs_revision', 'approved', 'rejected')),
    review_comment TEXT,
    created_by     UUID REFERENCES users(id) ON DELETE SET NULL,
    reviewed_by    UUID REFERENCES users(id) ON DELETE SET NULL,
    reviewed_at    TIMESTAMPTZ,
    pnl_entry_id   UUID REFERENCES fest_pnl_entries(id) ON DELETE SET NULL,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE INDEX IF NOT EXISTS idx_hospitality_budget_items_guest
    ON hospitality_budget_items (guest_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_hospitality_budget_items_pending
    ON hospitality_budget_items (fest_id, created_at ASC)
    WHERE status = 'pending_approval';
