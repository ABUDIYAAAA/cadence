-- Fests, global permission catalog, per-fest permission groups, and lazy email invites

DO $$ BEGIN
    CREATE TYPE fest_status AS ENUM ('draft', 'active', 'archived');
EXCEPTION WHEN duplicate_object THEN NULL;
END $$;

CREATE TABLE IF NOT EXISTS fests (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    slug VARCHAR(80) NOT NULL UNIQUE,
    name VARCHAR(200) NOT NULL,
    logo_url TEXT NULL,
    logo_key TEXT NULL,
    logo_status VARCHAR(20) NOT NULL DEFAULT 'none' CHECK (logo_status IN ('none', 'processing', 'ready', 'failed')),
    start_date TIMESTAMPTZ NULL,
    end_date TIMESTAMPTZ NULL,
    status fest_status NOT NULL DEFAULT 'draft',
    owner_id UUID NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT chk_fests_dates CHECK (end_date IS NULL OR start_date IS NULL OR end_date >= start_date)
);

CREATE INDEX IF NOT EXISTS idx_fests_owner_id ON fests (owner_id);
CREATE INDEX IF NOT EXISTS idx_fests_owner_active ON fests (owner_id) WHERE status = 'active';

-- Concurrency-safe DB invariant: at most 2 active fests per owner at a time.
-- Unlimited draft and archived fests are allowed.
CREATE OR REPLACE FUNCTION fn_fests_enforce_max_two_active()
RETURNS TRIGGER AS $$
DECLARE
    v_active_count INT;
BEGIN
    IF NEW.status <> 'active' THEN
        RETURN NEW;
    END IF;

    PERFORM pg_advisory_xact_lock(hashtext('fest_active_owner:' || NEW.owner_id::text));

    SELECT COUNT(*) INTO v_active_count
    FROM fests
    WHERE owner_id = NEW.owner_id
      AND status = 'active'
      AND id <> NEW.id;

    IF v_active_count >= 2 THEN
        RAISE EXCEPTION 'owner % already has 2 active fests', NEW.owner_id
            USING ERRCODE = 'check_violation';
    END IF;

    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS trg_fests_max_two_active ON fests;
CREATE TRIGGER trg_fests_max_two_active
BEFORE INSERT OR UPDATE OF status, owner_id ON fests
FOR EACH ROW EXECUTE FUNCTION fn_fests_enforce_max_two_active();

-- Global permission catalog
CREATE TABLE IF NOT EXISTS permissions (
    key VARCHAR(80) PRIMARY KEY,
    description TEXT NOT NULL
);

INSERT INTO permissions (key, description) VALUES
    ('fest.read', 'View fest details, members, and groups'),
    ('fest.update', 'Update fest metadata and dates'),
    ('fest.delete', 'Delete a fest'),
    ('fest.logo.upload', 'Upload or replace fest logo'),
    ('fest.members.manage', 'Add or remove fest members and assign groups'),
    ('fest.groups.manage', 'Create, edit, or delete fest permission groups')
ON CONFLICT (key) DO NOTHING;

-- Per-fest permission groups (roles)
CREATE TABLE IF NOT EXISTS fest_permission_groups (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    fest_id UUID NOT NULL REFERENCES fests(id) ON DELETE CASCADE,
    name VARCHAR(80) NOT NULL,
    is_system BOOLEAN NOT NULL DEFAULT FALSE,
    is_organiser BOOLEAN NOT NULL DEFAULT FALSE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE (fest_id, name)
);

CREATE INDEX IF NOT EXISTS idx_fest_permission_groups_fest_id ON fest_permission_groups (fest_id);

-- Permissions granted to each fest permission group
CREATE TABLE IF NOT EXISTS fest_group_permissions (
    group_id UUID NOT NULL REFERENCES fest_permission_groups(id) ON DELETE CASCADE,
    permission_key VARCHAR(80) NOT NULL REFERENCES permissions(key) ON DELETE CASCADE,
    PRIMARY KEY (group_id, permission_key)
);

-- Fest members (user_id is NULL for pending/lazy email invites until first Kael login)
CREATE TABLE IF NOT EXISTS fest_members (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    fest_id UUID NOT NULL REFERENCES fests(id) ON DELETE CASCADE,
    user_id UUID NULL REFERENCES users(id) ON DELETE CASCADE,
    email VARCHAR(255) NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE (fest_id, email)
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_fest_members_fest_user
    ON fest_members (fest_id, user_id)
    WHERE user_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_fest_members_user_id
    ON fest_members (user_id)
    WHERE user_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_fest_members_pending_email
    ON fest_members (LOWER(email))
    WHERE user_id IS NULL;

-- Many-to-many assignment of permission groups to fest members
CREATE TABLE IF NOT EXISTS fest_member_groups (
    member_id UUID NOT NULL REFERENCES fest_members(id) ON DELETE CASCADE,
    group_id UUID NOT NULL REFERENCES fest_permission_groups(id) ON DELETE CASCADE,
    PRIMARY KEY (member_id, group_id)
);

CREATE INDEX IF NOT EXISTS idx_fest_member_groups_group_id ON fest_member_groups (group_id);
