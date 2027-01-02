package service

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/stretchr/testify/require"
)

type publicAnnouncementRepo struct {
	announcementRepoStub
	records []Announcement
}

func (r *publicAnnouncementRepo) ListActive(context.Context, time.Time, *int64) ([]Announcement, error) {
	return r.records, nil
}

func TestAnnouncementPublicVisibility(t *testing.T) {
	p := domain.AnnouncementPublicDisplay{Pages: []string{"home", "register"}, Mode: "banner", Tone: "success", PublicOnly: true}
	target, err := (AnnouncementTargeting{Public: &p}).NormalizeAndValidate()
	require.NoError(t, err)
	require.False(t, target.Matches(1, 0, nil))
	a := Announcement{ID: 17, Status: AnnouncementStatusActive, Targeting: target, Title: "Service restored"}
	old, draft, expired, future, custom, invalid := a, a, a, a, a, a
	old.Targeting.Public = nil
	require.True(t, old.Targeting.Matches(1, 0, nil))
	draft.Status = AnnouncementStatusDraft
	past, next := time.Now().Add(-time.Hour), time.Now().Add(time.Hour)
	expired.EndsAt = &past
	future.StartsAt = &next
	custom.Targeting.AnyOf = []AnnouncementConditionGroup{{}}
	_, err = custom.Targeting.NormalizeAndValidate()
	require.Error(t, err)
	bad := p
	bad.Pages = []string{"admin"}
	invalid.Targeting.Public = &bad
	_, err = invalid.Targeting.NormalizeAndValidate()
	require.Error(t, err)
	repo := &publicAnnouncementRepo{records: []Announcement{old, draft, expired, future, custom, invalid, a}}
	got, err := NewAnnouncementService(repo, nil, nil, nil).ListPublic(context.Background())
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.Equal(t, p.Pages, got[0].Pages)
	siteCtx := WithSubsiteTenant(context.Background(), &Subsite{ID: 7, Status: "active"})
	forSite, err := NewAnnouncementService(repo, nil, nil, nil).ListPublic(siteCtx)
	require.NoError(t, err)
	require.Empty(t, forSite)
	shared := a
	shared.Targeting.IncludeSubsites = true
	repo.records = append(repo.records, shared)
	forSite, err = NewAnnouncementService(repo, nil, nil, nil).ListPublic(siteCtx)
	require.NoError(t, err)
	require.Equal(t, got, forSite)
	b, err := json.Marshal(got)
	require.NoError(t, err)
	for _, key := range []string{"targeting", "any_of", "created_by", "public_only", "read_at"} {
		require.NotContains(t, string(b), key)
	}
	p.PublicOnly = false
	require.True(t, target.Matches(1, 0, nil))
}
