package grpcapi

import (
	"bytes"
	"testing"

	"omny.dev/proto/access"
	pb "omny.dev/proto/logs/v1"
	"omny.dev/server/internal/config"
)

func TestAccessSnapshotPolicy(t *testing.T) {
	c := &config.Config{}
	project := func() *pb.AccessHeader {
		h := &pb.AccessHeader{}
		if err := policy(c, h, new(access.Builder)); err != nil {
			t.Fatal(err)
		}
		return h
	}
	first := project()
	c.IngestSources = map[string][]string{}
	second := project()
	c.AgentLogCertificates = map[string][]string{}
	third := project()
	if first.RestrictIngest || first.RestrictAgent || !second.RestrictIngest || second.RestrictAgent || !third.RestrictAgent || bytes.Equal(first.PolicyHash, second.PolicyHash) || bytes.Equal(second.PolicyHash, third.PolicyHash) {
		t.Fatal("nil and empty ACLs collapsed")
	}
	c.AgentLogCertificates["A"] = []string{"vm"}
	a := project()
	delete(c.AgentLogCertificates, "A")
	c.AgentLogCertificates["B"] = []string{"vm"}
	if bytes.Equal(a.PolicyHash, project().PolicyHash) {
		t.Fatal("unchanged policy digest")
	}
}
