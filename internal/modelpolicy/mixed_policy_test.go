package modelpolicy

import (
	"context"
	"testing"

	"github.com/pashagolub/pgxmock/v4"
)

func TestMixedPolicyIndependentOfRowOrder(t *testing.T) {
	for _, rows := range [][][2]string{
		{{"A", "allow"}, {"B", "deny"}, {"C", "allow"}, {"c", "deny"}},
		{{"C", "deny"}, {"c", "allow"}, {"b", "deny"}, {"a", "allow"}},
	} {
		db, err := pgxmock.NewPool()
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		data := pgxmock.NewRows([]string{"name", "mode"})
		for _, row := range rows {
			data.AddRow(row[0], row[1])
		}
		db.ExpectQuery("SELECT").WillReturnRows(data)
		result, err := db.Query(context.Background(), "SELECT")
		if err != nil {
			t.Fatal(err)
		}
		fresh := collectPolicies(result, map[string]*subjectPolicy{}, "u:", func(scan func(...any) error) (string, string, string, error) {
			var name, mode string
			err := scan(&name, &mode)
			return "7", name, mode, err
		})
		for _, name := range []string{"a", "b", "c", "other"} {
			if got, want := fresh["u:7"].verdict(name), name != "a"; got != want {
				t.Errorf("%v: %s forbidden=%v, want %v", rows, name, got, want)
			}
		}
	}
}

func TestOwnerCacheOnReassignment(t *testing.T) {
	c := New(nil)
	member := ownerKey{tenant: "a", username: "member"}
	existing := ownerKey{tenant: "b", username: "member"}
	newUser := ownerKey{tenant: "a", username: "new-user"}
	c.setOwnerRef(member, OwnerAccess{UserID: 42, OrgID: 7}, 0)
	c.setOwnerRef(existing, OwnerAccess{UserID: 99, OrgID: 8, Blocked: true}, 0)
	c.setOwnerRef(newUser, OwnerAccess{}, 0)
	c.InvalidateUser(42)
	c.setOwnerRef(member, OwnerAccess{UserID: 42, OrgID: 7}, 0) // delayed lookup
	for _, k := range []ownerKey{member, newUser} {
		if _, ok := c.ownerCache[k]; ok {
			t.Errorf("stale owner %v", k)
		}
		if _, ok := c.ownerExp[k]; ok {
			t.Errorf("stale expiry %v", k)
		}
	}
	if c.ownerCache[existing].UserID != 99 || !c.ownerCache[existing].Blocked {
		t.Error("unrelated owner evicted")
	}
	c.InvalidateOrg(8)
	if len(c.ownerCache)+len(c.ownerExp) != 0 {
		t.Error("organization invalidation retained a blocked account")
	}
	c.setOwnerRef(member, OwnerAccess{UserID: 42, OrgID: 7}, c.ownerRevision)
	c.InvalidateAll()
	if len(c.ownerCache)+len(c.ownerExp) != 0 {
		t.Error("full reset retained owner references")
	}
}

func TestLateReloadCannotRestoreInvalidatedPolicy(t *testing.T) {
	c := New(nil)
	for _, key := range []string{"t:a", "o:5", "u:7", "a:9"} {
		before := c.revision
		c.InvalidateSubject(key)
		deny := &subjectPolicy{deny: map[string]bool{"m": true}}
		c.storeSubject(key, deny, before)
		if _, ok := c.cache[key]; ok {
			t.Errorf("late reload restored stale data for %s", key)
		}
		c.storeSubject(key, deny, c.revision)
		if !c.cache[key].verdict("m") {
			t.Errorf("fresh data for %s missing", key)
		}
	}
}
