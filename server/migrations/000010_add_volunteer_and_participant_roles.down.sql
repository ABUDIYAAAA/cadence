DELETE FROM fest_permission_groups
WHERE is_system = TRUE AND name IN ('volunteer', 'participant');
