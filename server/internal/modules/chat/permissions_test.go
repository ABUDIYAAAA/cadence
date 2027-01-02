package chat

import (
	"context"
	"testing"
)

type fakeFestAudience struct {
	members map[string]bool
	roles   map[string][]string // roleID -> userIDs
	mods    []string
}

func (f fakeFestAudience) IsMemberUser(_ context.Context, _, userID string) (bool, error) {
	return f.members[userID], nil
}

func (f fakeFestAudience) HasMemberPermission(_ context.Context, _, userID, _ string) (bool, error) {
	for _, m := range f.mods {
		if m == userID {
			return true, nil
		}
	}
	return false, nil
}

func (f fakeFestAudience) UserHasAnyRole(_ context.Context, _, userID string, roleIDs []string) (bool, error) {
	for _, rid := range roleIDs {
		for _, u := range f.roles[rid] {
			if u == userID {
				return true, nil
			}
		}
	}
	return false, nil
}

func (f fakeFestAudience) ListMemberUserIDs(_ context.Context, _ string) ([]string, error) {
	out := make([]string, 0, len(f.members))
	for uid, ok := range f.members {
		if ok {
			out = append(out, uid)
		}
	}
	return out, nil
}

func (f fakeFestAudience) ListRoleMemberUserIDs(_ context.Context, _ string, roleIDs []string) ([]string, error) {
	var out []string
	for _, rid := range roleIDs {
		out = append(out, f.roles[rid]...)
	}
	return out, nil
}

func (f fakeFestAudience) ListPermissionHolderUserIDs(_ context.Context, _, _ string) ([]string, error) {
	return f.mods, nil
}

type fakeEventAudience struct {
	audience     map[string][]string // eventID -> userIDs
	participants map[string][]string
	organisers   map[string][]string
}

func contains(list []string, target string) bool {
	for _, v := range list {
		if v == target {
			return true
		}
	}
	return false
}

func (e fakeEventAudience) EventBelongsToFest(_ context.Context, _, _ string) (bool, error) {
	return true, nil
}

func (e fakeEventAudience) IsUserInEvent(_ context.Context, _, eventID, userID string) (bool, error) {
	return contains(e.audience[eventID], userID), nil
}

func (e fakeEventAudience) IsConfirmedParticipant(_ context.Context, eventID, userID string) (bool, error) {
	return contains(e.participants[eventID], userID), nil
}

func (e fakeEventAudience) IsEventOrganiser(_ context.Context, _, eventID, userID string) (bool, error) {
	return contains(e.organisers[eventID], userID), nil
}

func (e fakeEventAudience) ListEventAudienceUserIDs(_ context.Context, _, eventID string) ([]string, error) {
	return e.audience[eventID], nil
}

func (e fakeEventAudience) ListConfirmedParticipantUserIDs(_ context.Context, eventID string) ([]string, error) {
	return e.participants[eventID], nil
}

func (e fakeEventAudience) ListEventOrganiserUserIDs(_ context.Context, _, eventID string) ([]string, error) {
	return e.organisers[eventID], nil
}

func toMap(recs []MentionRecipient) map[string]string {
	m := make(map[string]string, len(recs))
	for _, r := range recs {
		m[r.UserID] = r.Kind
	}
	return m
}

func TestResolveMentionRecipients_EveryoneDoesNotLeakRestrictedChannel(t *testing.T) {
	fa := fakeFestAudience{
		members: map[string]bool{
			"owner":    true,
			"ops-1":    true,
			"ops-2":    true,
			"outsider": true,
			"blocked":  true,
			"guest-1":  true,
		},
		roles: map[string][]string{
			"role-ops": {"ops-1", "ops-2", "blocked"},
		},
		mods: []string{"owner"},
	}
	ea := fakeEventAudience{}

	cfg := &channelAudienceConfig{
		Channel: Channel{
			ID:               "ch-core-ops",
			FestID:           "fest-1",
			ScopeType:        ScopeCustom,
			AllowReadAllFest: false,
		},
		Rules: []ChannelRule{
			{TargetType: RuleTargetRole, TargetID: "role-ops", CanRead: true},
		},
		ExplicitMembers: []ChannelMember{
			// Explicitly deny read access to "blocked" even though they belong to role-ops.
			{UserID: "blocked", CanRead: false},
			// Explicitly grant read access to "guest-1".
			{UserID: "guest-1", CanRead: true},
		},
	}

	recs, err := resolveMentionRecipientsWithAudience(context.Background(), cfg, NotificationJob{
		FestID:          "fest-1",
		ChannelID:       "ch-core-ops",
		AuthorID:        "ops-1",
		MentionEveryone: true,
	}, fa, ea)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	got := toMap(recs)

	// Authorized readers (minus author ops-1): owner, ops-2, guest-1.
	for _, want := range []string{"owner", "ops-2", "guest-1"} {
		if got[want] != "everyone" {
			t.Fatalf("expected %q to receive everyone mention, got=%v", want, got)
		}
	}
	// Must NOT notify outsider, explicitly blocked user, or author.
	for _, forbid := range []string{"outsider", "blocked", "ops-1"} {
		if _, leaked := got[forbid]; leaked {
			t.Fatalf("SECURITY LEAK: unauthorized user %q received @everyone mention (got=%v)", forbid, got)
		}
	}
}

func TestResolveMentionRecipients_FiltersRoleAndUserMentionsByReadAccess(t *testing.T) {
	eventID := "ev-1"
	fa := fakeFestAudience{
		members: map[string]bool{
			"owner":    true,
			"ev-user":  true,
			"outsider": true,
		},
		roles: map[string][]string{
			"role-all": {"ev-user", "outsider"},
		},
		mods: []string{"owner"},
	}
	ea := fakeEventAudience{
		audience: map[string][]string{
			eventID: {"ev-user"},
		},
	}

	cfg := &channelAudienceConfig{
		Channel: Channel{
			ID:               "ch-ev-1",
			FestID:           "fest-1",
			ScopeType:        ScopeEvent,
			EventID:          &eventID,
			AllowReadAllFest: false,
		},
	}

	recs, err := resolveMentionRecipientsWithAudience(context.Background(), cfg, NotificationJob{
		FestID:           "fest-1",
		ChannelID:        "ch-ev-1",
		AuthorID:         "owner",
		MentionedRoleIDs: []string{"role-all"},
		MentionedUserIDs: []string{"outsider", "ev-user"},
	}, fa, ea)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	got := toMap(recs)

	if got["ev-user"] != "user" {
		t.Fatalf("expected ev-user to receive priority 'user' mention, got=%v", got)
	}
	if _, leaked := got["outsider"]; leaked {
		t.Fatalf("SECURITY LEAK: outsider received mention from event-scoped channel (got=%v)", got)
	}
	if _, self := got["owner"]; self {
		t.Fatalf("expected author owner to be excluded, got=%v", got)
	}
}
