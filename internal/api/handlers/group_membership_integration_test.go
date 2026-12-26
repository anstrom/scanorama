//go:build integration

package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/metrics"
	"github.com/anstrom/scanorama/internal/services"
	"github.com/anstrom/scanorama/test/helpers"
)

// Adding and removing follow one rule: a host ID that belongs to no host is a
// 404 naming it, and nothing changes. A host that exists is never an error.
func TestGroupMembership_UnknownHostIDs(t *testing.T) {
	if testing.Short() {
		t.Skip("requires PostgreSQL")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	database, _, err := helpers.ConnectToTestDatabase(ctx)
	if err != nil {
		t.Skipf("test database unavailable: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })

	groups := db.NewGroupRepository(database)
	hosts := db.NewHostRepository(database)
	router := newGroupRouter(NewGroupHandler(
		services.NewGroupService(groups, createTestLogger()), createTestLogger(), metrics.NewRegistry()))

	// 192.0.2.0/24 is reserved for documentation.
	ips := []string{"192.0.2.184", "192.0.2.185"}
	removeHosts := func() {
		for _, ip := range ips {
			_, err := database.ExecContext(context.Background(), "DELETE FROM hosts WHERE ip_address = $1::inet", ip)
			assert.NoError(t, err)
		}
	}
	removeHosts() // a killed earlier run may have left them
	t.Cleanup(removeHosts)

	createHost := func(ip string) uuid.UUID {
		host, err := hosts.CreateHost(ctx, db.CreateHostInput{IPAddress: ip, Status: db.HostStatusUp})
		require.NoError(t, err)
		return host.ID
	}
	member, outsider := createHost(ips[0]), createHost(ips[1])
	unknown1 := uuid.MustParse("00000000-0000-4000-8000-000000000001")
	unknown2 := uuid.MustParse("00000000-0000-4000-8000-000000000002")
	noGroup := uuid.MustParse("00000000-0000-4000-8000-000000000003")

	one := "host with ID " + unknown1.String() + " not found"
	two := "hosts with IDs " + unknown1.String() + ", " + unknown2.String() + " not found"
	missingGroup := "group with ID " + noGroup.String() + " not found"

	const add, remove = http.MethodPost, http.MethodDelete
	for _, tt := range []struct {
		name    string
		method  string
		noGroup bool
		ids     []uuid.UUID
		status  int
		want    string // the count on 200, the message on 404
		members int    // afterwards; the group starts with one
	}{
		{"add an unknown host", add, false, []uuid.UUID{unknown1}, 404, one, 1},
		{"remove an unknown host", remove, false, []uuid.UUID{unknown1}, 404, one, 1},
		{"add known and unknown", add, false, []uuid.UUID{outsider, unknown1}, 404, one, 1},
		{"remove known and unknown", remove, false, []uuid.UUID{member, unknown1}, 404, one, 1},
		{"add two unknown, repeated", add, false, []uuid.UUID{unknown2, unknown1, unknown2}, 404, two, 1},
		{"remove two unknown, repeated", remove, false, []uuid.UUID{unknown2, unknown1, unknown2}, 404, two, 1},
		{"add a member again", add, false, []uuid.UUID{member}, 200, `{"added":0}`, 1},
		{"remove a known non-member", remove, false, []uuid.UUID{outsider}, 200, `{"removed":0}`, 1},
		{"add a host twice", add, false, []uuid.UUID{outsider, outsider}, 200, `{"added":1}`, 2},
		{"remove a host twice", remove, false, []uuid.UUID{member, member}, 200, `{"removed":1}`, 0},
		{"add to an unknown group", add, true, []uuid.UUID{member, unknown1}, 404, missingGroup, 1},
		{"remove from an unknown group", remove, true, []uuid.UUID{member, unknown1}, 404, missingGroup, 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			group, err := groups.CreateGroup(ctx, db.CreateGroupInput{Name: "membership-" + uuid.NewString()})
			require.NoError(t, err)
			t.Cleanup(func() { assert.NoError(t, groups.DeleteGroup(context.Background(), group.ID)) })
			_, err = groups.AddHostsToGroup(ctx, group.ID, []uuid.UUID{member})
			require.NoError(t, err)

			target := group.ID
			if tt.noGroup {
				target = noGroup
			}
			raw := make([]string, len(tt.ids))
			for i, id := range tt.ids {
				raw[i] = strings.ToUpper(id.String())
			}
			body, err := json.Marshal(GroupMembershipRequest{HostIDs: raw})
			require.NoError(t, err)

			w := httptest.NewRecorder()
			router.ServeHTTP(w, httptest.NewRequest(tt.method, "/groups/"+target.String()+"/hosts",
				bytes.NewReader(body)))
			t.Logf("%d %s", w.Code, strings.TrimSpace(w.Body.String()))

			assert.Equal(t, tt.status, w.Code)
			if tt.status == http.StatusOK {
				assert.JSONEq(t, tt.want, w.Body.String())
			} else {
				var response map[string]any
				require.NoError(t, json.Unmarshal(w.Body.Bytes(), &response))
				assert.Equal(t, tt.want, response["message"])
			}

			after, err := groups.GetGroup(ctx, group.ID)
			require.NoError(t, err)
			assert.Equal(t, tt.members, after.MemberCount)
		})
	}
}
