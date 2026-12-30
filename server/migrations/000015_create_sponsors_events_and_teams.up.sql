-- Fest Sponsors, Events (POCs, sponsor links, visibility allowlists), Teams, and granular permissions.

-- 1. Granular permission catalog additions (Sponsors, Events, Teams)
INSERT INTO permissions (key, description, category, category_label, sort_order) VALUES
    ('fest.sponsors.read',   'View fest sponsors',                               'sponsors', 'Sponsor Management', 410),
    ('fest.sponsors.create', 'Add sponsors to the fest',                         'sponsors', 'Sponsor Management', 420),
    ('fest.sponsors.update', 'Edit fest sponsors and upload sponsor logos',      'sponsors', 'Sponsor Management', 430),
    ('fest.sponsors.delete', 'Delete fest sponsors',                             'sponsors', 'Sponsor Management', 440),

    ('fest.events.read',     'View all fest events including drafts & archived', 'events',   'Event Management',   510),
    ('fest.events.create',   'Create events inside the fest',                    'events',   'Event Management',   520),
    ('fest.events.update',   'Edit event details, POCs, sponsors, and banners',  'events',   'Event Management',   530),
    ('fest.events.delete',   'Delete events from the fest',                      'events',   'Event Management',   540),

    ('fest.teams.read',      'View all teams and team members in fest events',   'teams',    'Team Management',    610),
    ('fest.teams.manage',    'Approve, reject, edit, or disband event teams',    'teams',    'Team Management',    620)
ON CONFLICT (key) DO UPDATE
SET description    = EXCLUDED.description,
    category       = EXCLUDED.category,
    category_label = EXCLUDED.category_label,
    sort_order     = EXCLUDED.sort_order;

-- Backfill default system roles on existing fests:
-- owner: all 10 new permissions
INSERT INTO fest_group_permissions (group_id, permission_key)
SELECT g.id, p.key
FROM fest_permission_groups g
CROSS JOIN permissions p
WHERE g.is_system = TRUE AND g.name = 'owner'
  AND p.category IN ('sponsors', 'events', 'teams')
ON CONFLICT DO NOTHING;

-- organiser: all 10 new permissions
INSERT INTO fest_group_permissions (group_id, permission_key)
SELECT g.id, p.key
FROM fest_permission_groups g
CROSS JOIN permissions p
WHERE g.is_system = TRUE AND g.name = 'organiser'
  AND p.category IN ('sponsors', 'events', 'teams')
ON CONFLICT DO NOTHING;

-- volunteer: read-only on sponsors, events, and teams
INSERT INTO fest_group_permissions (group_id, permission_key)
SELECT g.id, p.key
FROM fest_permission_groups g
CROSS JOIN (VALUES
    ('fest.sponsors.read'),
    ('fest.events.read'),
    ('fest.teams.read')
) AS p(key)
WHERE g.is_system = TRUE AND g.name = 'volunteer'
ON CONFLICT DO NOTHING;

-- 2. Fest Sponsors
CREATE TABLE IF NOT EXISTS fest_sponsors (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    fest_id UUID NOT NULL REFERENCES fests(id) ON DELETE CASCADE,
    name VARCHAR(160) NOT NULL,
    title VARCHAR(120) NOT NULL,
    website_url TEXT NULL,
    logo_url TEXT NULL,
    logo_key TEXT NULL,
    logo_status VARCHAR(20) NOT NULL DEFAULT 'none' CHECK (logo_status IN ('none', 'processing', 'ready', 'failed')),
    sort_order INT NOT NULL DEFAULT 0,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE INDEX IF NOT EXISTS idx_fest_sponsors_fest_order
    ON fest_sponsors (fest_id, sort_order ASC, created_at ASC);

-- 3. Events
CREATE TABLE IF NOT EXISTS events (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    fest_id UUID NOT NULL REFERENCES fests(id) ON DELETE CASCADE,
    slug VARCHAR(100) NOT NULL,
    name VARCHAR(200) NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    venue VARCHAR(255) NOT NULL DEFAULT '',
    start_time TIMESTAMPTZ NOT NULL,
    end_time TIMESTAMPTZ NOT NULL,
    banner_url TEXT NULL,
    banner_key TEXT NULL,
    banner_status VARCHAR(20) NOT NULL DEFAULT 'none' CHECK (banner_status IN ('none', 'processing', 'ready', 'failed')),
    status VARCHAR(20) NOT NULL DEFAULT 'draft' CHECK (status IN ('draft', 'published', 'archived')),
    visibility VARCHAR(20) NOT NULL DEFAULT 'public' CHECK (visibility IN ('public', 'restricted')),
    participation_mode VARCHAR(20) NOT NULL DEFAULT 'solo' CHECK (participation_mode IN ('solo', 'team')),
    can_form_teams BOOLEAN NOT NULL DEFAULT FALSE,
    min_team_size INT NOT NULL DEFAULT 1,
    max_team_size INT NOT NULL DEFAULT 1,
    teams_require_approval BOOLEAN NOT NULL DEFAULT FALSE,
    allow_multiple_teams BOOLEAN NOT NULL DEFAULT FALSE,
    created_by UUID NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT uq_events_fest_slug UNIQUE (fest_id, slug),
    CONSTRAINT chk_events_times CHECK (end_time >= start_time),
    CONSTRAINT chk_events_team_sizes CHECK (min_team_size >= 1 AND max_team_size >= min_team_size),
    CONSTRAINT chk_events_solo_no_teams CHECK (participation_mode = 'team' OR can_form_teams = FALSE)
);

CREATE INDEX IF NOT EXISTS idx_events_fest_status_start
    ON events (fest_id, status, start_time ASC);

-- 4. Event POCs (Points of Contact — organiser fest members)
CREATE TABLE IF NOT EXISTS event_pocs (
    event_id UUID NOT NULL REFERENCES events(id) ON DELETE CASCADE,
    member_id UUID NOT NULL REFERENCES fest_members(id) ON DELETE CASCADE,
    PRIMARY KEY (event_id, member_id)
);

CREATE INDEX IF NOT EXISTS idx_event_pocs_member_id ON event_pocs (member_id);

-- 5. Event <-> Fest Sponsor links
CREATE TABLE IF NOT EXISTS event_sponsors (
    event_id UUID NOT NULL REFERENCES events(id) ON DELETE CASCADE,
    sponsor_id UUID NOT NULL REFERENCES fest_sponsors(id) ON DELETE CASCADE,
    sort_order INT NOT NULL DEFAULT 0,
    PRIMARY KEY (event_id, sponsor_id)
);

CREATE INDEX IF NOT EXISTS idx_event_sponsors_sponsor_id ON event_sponsors (sponsor_id);

-- 6. Restricted event allowlists (lazy emails + fest roles)
CREATE TABLE IF NOT EXISTS event_allowed_users (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    event_id UUID NOT NULL REFERENCES events(id) ON DELETE CASCADE,
    user_id UUID NULL REFERENCES users(id) ON DELETE CASCADE,
    email VARCHAR(255) NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT uq_event_allowed_users_event_email UNIQUE (event_id, email)
);

CREATE INDEX IF NOT EXISTS idx_event_allowed_users_user_id
    ON event_allowed_users (event_id, user_id)
    WHERE user_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_event_allowed_users_pending_email
    ON event_allowed_users (LOWER(email))
    WHERE user_id IS NULL;

CREATE TABLE IF NOT EXISTS event_allowed_roles (
    event_id UUID NOT NULL REFERENCES events(id) ON DELETE CASCADE,
    group_id UUID NOT NULL REFERENCES fest_permission_groups(id) ON DELETE CASCADE,
    PRIMARY KEY (event_id, group_id)
);

CREATE INDEX IF NOT EXISTS idx_event_allowed_roles_group_id ON event_allowed_roles (group_id);

-- 7. Event Teams & Team Members
CREATE TABLE IF NOT EXISTS event_teams (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    event_id UUID NOT NULL REFERENCES events(id) ON DELETE CASCADE,
    name VARCHAR(120) NOT NULL,
    join_code VARCHAR(12) NOT NULL,
    leader_id UUID NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    status VARCHAR(20) NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'approved', 'rejected')),
    rejection_reason TEXT NULL,
    reviewed_by UUID NULL REFERENCES users(id) ON DELETE SET NULL,
    reviewed_at TIMESTAMPTZ NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT uq_event_teams_event_name UNIQUE (event_id, name),
    CONSTRAINT uq_event_teams_event_join_code UNIQUE (event_id, join_code)
);

CREATE INDEX IF NOT EXISTS idx_event_teams_event_status
    ON event_teams (event_id, status, created_at ASC);

CREATE TABLE IF NOT EXISTS event_team_members (
    team_id UUID NOT NULL REFERENCES event_teams(id) ON DELETE CASCADE,
    event_id UUID NOT NULL REFERENCES events(id) ON DELETE CASCADE,
    user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    joined_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (team_id, user_id)
);

CREATE INDEX IF NOT EXISTS idx_event_team_members_event_user
    ON event_team_members (event_id, user_id);

CREATE INDEX IF NOT EXISTS idx_event_team_members_user_id
    ON event_team_members (user_id);
