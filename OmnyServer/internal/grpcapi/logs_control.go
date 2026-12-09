package grpcapi

import (
	"context"
	"slices"

	"github.com/jackc/pgx/v5"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
	"omny.dev/pkg/protocol"
	pb "omny.dev/proto/logs/v1"
	"omny.dev/server/internal/config"
	"omny.dev/server/internal/store"
)

type LogsControl struct {
	pb.UnimplementedLogsControlServer
	DB     *store.Postgres
	Config *config.Config
}

func (s *LogsControl) authorize(ctx context.Context) error {
	p, ok := peer.FromContext(ctx)
	if ok {
		info, ok := p.AuthInfo.(credentials.TLSInfo)
		if ok && s.Config.LogsControlFingerprint != "" && protocol.VerifiedFingerprint(info.State) == s.Config.LogsControlFingerprint {
			return nil
		}
	}
	// The receiver must retain pending data if its own service credential is stale.
	return status.Error(codes.Unauthenticated, "logs service identity required")
}
func (s *LogsControl) Lookup(ctx context.Context, r *pb.HostKey) (*pb.Host, error) {
	if err := s.authorize(ctx); err != nil {
		return nil, err
	}
	if r.Hostid <= 0 {
		return nil, status.Error(codes.InvalidArgument, "hostid required")
	}
	return s.DB.LogHost(ctx, r.Hostid, "")
}
func (s *LogsControl) Resolve(ctx context.Context, r *pb.Source) (*pb.Host, error) {
	if err := s.authorize(ctx); err != nil {
		return nil, err
	}
	denied := status.Error(codes.PermissionDenied, "source_mismatch")
	if r.Name == "" || r.Hostid < 0 {
		return nil, denied
	}
	if m := s.Config.IngestSources; m != nil && !slices.Contains(m[r.Fingerprint], r.Name) {
		return nil, denied
	}
	if !r.Proxied {
		if allowed := s.Config.AgentLogCertificates; allowed != nil && r.Fingerprint != "" && !slices.Contains(allowed[r.Fingerprint], r.Name) {
			return nil, denied
		}
		if _, proxyIdentity := s.Config.ProxyBindings[r.Fingerprint]; proxyIdentity || r.ConfigId != "" || r.Hostid != 0 {
			return nil, denied
		}
		return s.DB.LogHost(ctx, 0, r.Name)
	}
	binding, ok := s.Config.ProxyBindings[r.Fingerprint]
	if !ok || r.Hostid == 0 || r.ConfigId == "" {
		return nil, denied
	}
	snapshot, err := s.DB.ProxySnapshot(ctx, binding.ID, r.ConfigId)
	if err == pgx.ErrNoRows {
		return nil, status.Error(codes.Unavailable, "assignment_unavailable")
	}
	if err != nil {
		return nil, err
	}
	for _, h := range snapshot.Hosts {
		if h.AcceptsLogs && h.Hostid == uint64(r.Hostid) && h.Name == r.Name {
			return s.DB.LogHost(ctx, r.Hostid, "")
		}
	}
	return nil, denied
}
func (s *LogsControl) ClaimLogIDs(ctx context.Context, r *pb.IDs) (*pb.IDs, error) {
	if err := s.authorize(ctx); err != nil {
		return nil, err
	}
	if len(r.Ids) > 1000 {
		return nil, status.Error(codes.InvalidArgument, "too many IDs")
	}
	for _, id := range r.Ids {
		if !protocol.ValidSampleID(id) {
			return nil, status.Error(codes.InvalidArgument, "invalid ID")
		}
	}
	conflicts, err := s.DB.ClaimLogs(ctx, r.Ids)
	return &pb.IDs{Ids: conflicts}, err
}
func (s *LogsControl) Changes(ctx context.Context, r *pb.Cursor) (*pb.ChangesPage, error) {
	if err := s.authorize(ctx); err != nil {
		return nil, err
	}
	if r.After < 0 {
		return nil, status.Error(codes.InvalidArgument, "invalid cursor")
	}
	return s.DB.LogChanges(ctx, r.After)
}
