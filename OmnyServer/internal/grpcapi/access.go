package grpcapi

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
	"log/slog"
	"omny.dev/proto/access"
	pb "omny.dev/proto/logs/v1"
	"omny.dev/server/internal/config"
	"omny.dev/server/internal/store"
)

type publisher struct {
	pb.UnimplementedAccessSnapshotsServer
	control *LogsControl
	slots   chan struct{}
}

func RegisterLogsControl(server grpc.ServiceRegistrar, db *store.Postgres, cfg *config.Config) {
	control := &LogsControl{DB: db, Config: cfg}
	pb.RegisterLogsControlServer(server, control)
	pb.RegisterAccessSnapshotsServer(server, &publisher{control: control, slots: make(chan struct{}, 2)})
}

// Configuration is immutable for the lifetime of the listener. Copy only
// decision fields into the generation before opening the database transaction.
func policy(c *config.Config, h *pb.AccessHeader, b *access.Builder) error {
	h.Epoch = max(1, c.LogsAccessEpoch)
	h.RestrictAgent = c.AgentLogCertificates != nil
	h.RestrictIngest = c.IngestSources != nil
	for i, m := range []map[string][]string{c.IngestSources, c.AgentLogCertificates} {
		for _, fp := range slices.Sorted(maps.Keys(m)) {
			names := slices.Clone(m[fp])
			slices.Sort(names)
			for _, name := range slices.Compact(names) {
				if err := b.Add(&pb.AccessRow{Kind: pb.AccessRow_INGEST + pb.AccessRow_Kind(i), Fingerprint: fp, Name: name}); err != nil {
					return err
				}
			}
		}
	}
	bindings := map[string]uint64{}
	for _, fp := range slices.Sorted(maps.Keys(c.ProxyBindings)) {
		id := c.ProxyBindings[fp].ID
		bindings[fp] = id
		if err := b.Add(&pb.AccessRow{Kind: pb.AccessRow_BINDING, Fingerprint: fp, ProxyId: int64(id)}); err != nil {
			return err
		}
	}
	raw, err := json.Marshal([]any{c.LogsControlFingerprint, c.IngestSources, c.AgentLogCertificates, bindings})
	if err != nil {
		return err
	}
	sum := sha256.Sum256(raw)
	h.PolicyHash = sum[:]
	return nil
}

func (s *publisher) Fetch(req *pb.AccessRequest, stream grpc.ServerStreamingServer[pb.AccessFrame]) error {
	ctx := stream.Context()
	if err := s.control.authorize(ctx); err != nil {
		return err
	}
	p, _ := peer.FromContext(ctx)
	limit, err := access.PeerLimit(p, time.Now())
	if err != nil {
		return status.Error(codes.Unauthenticated, "expired control identity")
	}
	if d, ok := ctx.Deadline(); !ok || time.Until(d) > 12*time.Second || len(req.Challenge) != 32 {
		return status.Error(codes.InvalidArgument, "bounded deadline and challenge required")
	}
	select {
	case s.slots <- struct{}{}:
		defer func() { <-s.slots }()
	default:
		return status.Error(codes.ResourceExhausted, "snapshot busy")
	}
	h := &pb.AccessHeader{Schema: 1, Challenge: req.Challenge}
	if slices.Contains(metadata.ValueFromIncomingContext(ctx, access.CompactMetadata), "1") {
		h.Schema = access.CompactSchema
	}
	var b access.Builder
	var gen int64
	var frames []*pb.AccessFrame
	if err = policy(s.control.Config, h, &b); err == nil {
		gen, err = s.control.DB.AccessCut(ctx, h, &b, limit)
	}
	if err == nil {
		frames, err = b.Build(gen, h)
	}
	switch {
	case errors.Is(err, access.ErrLimit):
		rows, size := b.Usage()
		slog.Error("access snapshot capacity exceeded", "rows", rows, "estimated_bytes", size, "error", err)
		return status.Error(codes.ResourceExhausted, "snapshot capacity exceeded")
	case err != nil:
		return status.Error(codes.Unavailable, "snapshot cut unavailable")
	}
	if rows, size := b.Usage(); rows >= access.MaxRows*8/10 || size >= access.MaxBytes*8/10 {
		slog.Warn("access snapshot at 80% capacity or higher", "rows", rows, "estimated_bytes", size)
	}
	for _, frame := range frames {
		if frame.Seal != nil && !s.control.DB.AccessCurrent(ctx, h) {
			return status.Error(codes.Aborted, "policy changed")
		}
		if err = stream.Send(frame); err != nil {
			return err
		}
	}
	return nil
}
