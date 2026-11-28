package auth

import "testing"

func TestHasRole(t *testing.T) {
	cases := []struct {
		user    string
		allowed []string
		want    bool
	}{
		{RoleAdmin, []string{RoleConfigAdmin}, true},
		{RoleConfigAdmin, []string{RoleConfigAdmin}, true},
		{RoleSecurityAdmin, []string{RoleSecurityAdmin}, true},
		{RoleOperator, []string{RoleOperator}, true},
		{RoleReadOnly, []string{RoleReadOnly}, true},
		{RoleReadOnly, []string{RoleConfigAdmin}, false},
		{RoleOperator, []string{RoleConfigAdmin}, false},
		{RoleConfigAdmin, []string{RoleSecurityAdmin}, false},
		{RoleGuest, []string{RoleConfigAdmin}, false},
		{RoleUser, []string{RoleConfigAdmin}, false},
		{RoleAdmin, []string{RoleSecurityAdmin, RoleConfigAdmin, RoleOperator}, true},
	}

	for _, c := range cases {
		if got := HasRole(c.user, c.allowed...); got != c.want {
			t.Fatalf("HasRole(%q, %v) = %v, want %v", c.user, c.allowed, got, c.want)
		}
	}
}
