package clusterapi

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	resourcemanager "google.golang.org/api/cloudresourcemanager/v3"
)

func TestAddMemberToRole(t *testing.T) {
	const (
		member      = "serviceAccount:test-abcde-m@test-project.iam.gserviceaccount.com"
		otherMember = "serviceAccount:other@test-project.iam.gserviceaccount.com"
		role        = "roles/compute.instanceAdmin"
		otherRole   = "roles/storage.admin"
	)

	cases := []struct {
		name     string
		policy   *resourcemanager.Policy
		expected []*resourcemanager.Binding
	}{
		{
			name:   "empty policy creates binding with a single member",
			policy: &resourcemanager.Policy{},
			expected: []*resourcemanager.Binding{
				{Role: role, Members: []string{member}},
			},
		},
		{
			name: "no binding for role creates binding with a single member",
			policy: &resourcemanager.Policy{Bindings: []*resourcemanager.Binding{
				{Role: otherRole, Members: []string{otherMember}},
			}},
			expected: []*resourcemanager.Binding{
				{Role: otherRole, Members: []string{otherMember}},
				{Role: role, Members: []string{member}},
			},
		},
		{
			name: "existing binding appends the member once",
			policy: &resourcemanager.Policy{Bindings: []*resourcemanager.Binding{
				{Role: role, Members: []string{otherMember}},
			}},
			expected: []*resourcemanager.Binding{
				{Role: role, Members: []string{otherMember, member}},
			},
		},
		{
			name: "member already present is left untouched",
			policy: &resourcemanager.Policy{Bindings: []*resourcemanager.Binding{
				{Role: role, Members: []string{otherMember, member}},
			}},
			expected: []*resourcemanager.Binding{
				{Role: role, Members: []string{otherMember, member}},
			},
		},
		{
			name: "empty binding for role appends the member once",
			policy: &resourcemanager.Policy{Bindings: []*resourcemanager.Binding{
				{Role: role, Members: []string{}},
			}},
			expected: []*resourcemanager.Binding{
				{Role: role, Members: []string{member}},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, addMemberToRole(tc.policy, role, member))
			assert.Equal(t, tc.expected, tc.policy.Bindings)

			for _, b := range tc.policy.Bindings {
				seen := map[string]int{}
				for _, m := range b.Members {
					seen[m]++
				}
				for m, n := range seen {
					assert.Equalf(t, 1, n, "member %q appears %d times in binding for role %q", m, n, b.Role)
				}
			}
		})
	}
}

// TestAddMemberToRoleIsIdempotent verifies that granting the same role twice --
// which happens when the installer retries SetIamPolicy after a conflict --
// does not accumulate duplicate members.
func TestAddMemberToRoleIsIdempotent(t *testing.T) {
	const (
		member = "serviceAccount:test-abcde-w@test-project.iam.gserviceaccount.com"
		role   = "roles/storage.admin"
	)

	policy := &resourcemanager.Policy{}
	for range 3 {
		require.NoError(t, addMemberToRole(policy, role, member))
	}

	require.Len(t, policy.Bindings, 1)
	assert.Equal(t, []string{member}, policy.Bindings[0].Members)
}
