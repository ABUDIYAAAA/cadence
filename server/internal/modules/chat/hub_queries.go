package chat

import (
	"context"
	"fmt"

	"devclubxnst.com/cadence/internal/modules/fests"
)

// ChannelSearchResult is a compact channel projection returned by global search.
type ChannelSearchResult struct {
	ID          string
	Slug        string
	Name        string
	Description string
}

// SearchChannels returns channels in festID matching the escaped ILIKE pattern.
// Callers MUST filter results through ResolveAccess (see Service.SearchReadableChannels).
func (r *Repository) SearchChannels(ctx context.Context, festID, pattern string, limit int) ([]Channel, error) {
	rows, err := r.db.Query(ctx, `
		SELECT id, fest_id, event_id, slug, name, description, scope_type,
		       allow_read_all_fest, allow_send_all_readers, allow_mention_everyone_readers,
		       is_archived, created_by, created_at, updated_at
		FROM chat_channels
		WHERE fest_id = $1::uuid
		  AND (name ILIKE $2 ESCAPE '\' OR description ILIKE $2 ESCAPE '\')
		ORDER BY name ASC
		LIMIT $3
	`, festID, pattern, limit)
	if err != nil {
		return nil, fmt.Errorf("search chat channels: %w", err)
	}
	defer rows.Close()

	out := make([]Channel, 0)
	for rows.Next() {
		var c Channel
		if err := rows.Scan(
			&c.ID, &c.FestID, &c.EventID, &c.Slug, &c.Name, &c.Description, &c.ScopeType,
			&c.AllowReadAllFest, &c.AllowSendAllReaders, &c.AllowMentionEveryoneReaders,
			&c.IsArchived, &c.CreatedBy, &c.CreatedAt, &c.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan chat channel search row: %w", err)
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate chat channel search rows: %w", err)
	}
	return out, nil
}

// SearchReadableChannels searches channels in fest matching pattern and returns only those
// userID is authorized to read or moderate via ResolveAccess.
func (s *Service) SearchReadableChannels(ctx context.Context, fest *fests.Fest, access *fests.MemberAccess, userID, pattern string, limit int) ([]ChannelSearchResult, error) {
	if limit <= 0 {
		return []ChannelSearchResult{}, nil
	}
	hasManage := access != nil && access.HasPermission(fests.PermFestChatManage)
	// Over-fetch so private channels filtered out by ResolveAccess don't hide readable ones.
	fetchLimit := limit * 5
	if fetchLimit < 100 {
		fetchLimit = 100
	}
	candidates, err := s.repo.SearchChannels(ctx, fest.ID, pattern, fetchLimit)
	if err != nil {
		return nil, err
	}
	out := make([]ChannelSearchResult, 0, min(len(candidates), limit))
	for i := range candidates {
		chAccess, err := s.repo.ResolveAccess(ctx, fest, &candidates[i], userID, hasManage)
		if err != nil {
			return nil, fmt.Errorf("resolve chat channel access during search: %w", err)
		}
		if !chAccess.CanRead && !chAccess.CanModerate {
			continue
		}
		out = append(out, ChannelSearchResult{
			ID:          candidates[i].ID,
			Slug:        candidates[i].Slug,
			Name:        candidates[i].Name,
			Description: candidates[i].Description,
		})
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}
