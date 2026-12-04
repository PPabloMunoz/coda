package store

import (
	"testing"
	"time"
)

func TestReleaseGroupCreatedAt(t *testing.T) {
	st := newTestStore(t)
	_ = st.CreateArtist(ctx(), Artist{ID: testArtistID, Name: "Test Artist"})

	rel := testRelease(testTrackID, testRelID, testGroupID)
	if err := st.SaveDiscography(ctx(), []FullReleaseParams{rel}); err != nil {
		t.Fatalf("SaveDiscography = %v", err)
	}

	got, err := st.GetReleaseGroup(ctx(), testGroupID)
	if err != nil {
		t.Fatalf("GetReleaseGroup = %v", err)
	}
	if got.CreatedAt == "" {
		t.Fatal("CreatedAt = empty, want RFC3339 timestamp")
	}
	if _, err := time.Parse(time.RFC3339, got.CreatedAt); err != nil {
		t.Errorf("CreatedAt = %q, want RFC3339: %v", got.CreatedAt, err)
	}
	first := got.CreatedAt

	// A re-import must not bump created_at.
	refreshed := testRelease(testTrackID, testRelID, testGroupID)
	refreshed.Group.Title = "Test Group Updated"
	if err := st.SaveDiscography(ctx(), []FullReleaseParams{refreshed}); err != nil {
		t.Fatalf("SaveDiscography refresh = %v", err)
	}
	got, err = st.GetReleaseGroup(ctx(), testGroupID)
	if err != nil {
		t.Fatalf("GetReleaseGroup refresh = %v", err)
	}
	if got.CreatedAt != first {
		t.Errorf("CreatedAt after refresh = %q, want %q (stable)", got.CreatedAt, first)
	}

	// List exposes created_at and sorts recently added first.
	ep := testRelease(testTrackID2, testRelID2, testGroupEP)
	ep.Group.Title = "EP Group"
	ep.Group.Type = "ep"
	ep.Title = "EP Release"
	if err := st.SaveDiscography(ctx(), []FullReleaseParams{ep}); err != nil {
		t.Fatalf("SaveDiscography ep = %v", err)
	}
	groups, _, err := st.ListReleaseGroups(ctx(), ReleaseGroupListOptions{
		PageOptions:    PageOptions{Limit: 20},
		SortOptions:    SortOptions{Sort: "created", Order: "desc"},
		IncludeRelease: true,
	})
	if err != nil {
		t.Fatalf("ListReleaseGroups created = %v", err)
	}
	if len(groups) != 2 {
		t.Fatalf("groups = %d, want 2", len(groups))
	}
	for _, g := range groups {
		if g.CreatedAt == "" {
			t.Errorf("group %q CreatedAt empty", g.ID)
		}
	}
	if groups[0].ID != testGroupEP {
		t.Errorf("first group = %q, want %q (most recently added)", groups[0].ID, testGroupEP)
	}
	groupsAsc, _, err := st.ListReleaseGroups(ctx(), ReleaseGroupListOptions{
		PageOptions: PageOptions{Limit: 20},
		SortOptions: SortOptions{Sort: "created", Order: "asc"},
	})
	if err != nil {
		t.Fatalf("ListReleaseGroups created asc = %v", err)
	}
	if len(groupsAsc) != 2 || groupsAsc[0].ID != testGroupID {
		t.Errorf("asc first = %v, want %q first", ids(groupsAsc), testGroupID)
	}
}

func ids(groups []ReleaseGroupParams) []string {
	out := make([]string, len(groups))
	for i, g := range groups {
		out[i] = g.ID
	}
	return out
}

func TestListLibraryArtistIDs(t *testing.T) {
	st := newTestStore(t)
	_ = st.CreateArtist(ctx(), Artist{ID: testArtistID, Name: "Test Artist"})
	_ = st.CreateArtist(ctx(), Artist{ID: testArtistB, Name: "Other"})

	ids, err := st.ListLibraryArtistIDs(ctx())
	if err != nil {
		t.Fatalf("ListLibraryArtistIDs = %v", err)
	}
	if len(ids) != 2 {
		t.Fatalf("ids = %v, want 2 artists", ids)
	}
	// Ordered for a stable fan-out.
	if ids[0] > ids[1] {
		t.Errorf("ids not ordered: %v", ids)
	}

	if _, err := st.DeleteArtist(ctx(), testArtistID, false); err != nil {
		t.Fatalf("DeleteArtist = %v", err)
	}
	ids, err = st.ListLibraryArtistIDs(ctx())
	if err != nil {
		t.Fatalf("ListLibraryArtistIDs after delete = %v", err)
	}
	if len(ids) != 1 || ids[0] != testArtistB {
		t.Errorf("ids after delete = %v, want [%q]", ids, testArtistB)
	}
}
