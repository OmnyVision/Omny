package ingest

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/jackc/pgx/v5"
	"omny.dev/proto/access"
	pb "omny.dev/proto/logs/v1"
)

func checkSnapshotCapacity(ctx context.Context, server, logs pgx.Tx) error {
	if _, err := server.Exec(ctx, "LOCK TABLE proxy_snapshots,logs_catalog_version IN SHARE MODE"); err != nil {
		return err
	}
	var revision, source int64
	if err := server.QueryRow(ctx, `SELECT revision, (SELECT coalesce(sum(octet_length(body)),0) FROM proxy_snapshots) FROM logs_catalog_version WHERE singleton`).Scan(&revision, &source); err != nil {
		return err
	}
	if source > access.MaxSourceBytes {
		return fmt.Errorf("%w: %d source bytes", access.ErrLimit, source)
	}
	var image []byte
	if err := logs.QueryRow(ctx, `SELECT image FROM logs_access WHERE singleton AND revision=$1 AND revision=(SELECT revision FROM logs_sync WHERE singleton) AND octet_length(image)<=$2`, revision, access.MaxBytes).Scan(&image); err != nil {
		return err
	}
	frames, err := access.Decode(image)
	if err != nil {
		return err
	}
	type assignment struct {
		id  int64
		key string
	}
	history := map[assignment]bool{}
	rows := 0
	for _, f := range frames {
		rows += len(f.Rows)
		for _, r := range f.Rows {
			if r.Kind == pb.AccessRow_ASSIGNMENT {
				history[assignment{r.ProxyId, r.ConfigId}] = true
			}
		}
	}
	rs, err := server.Query(ctx, "SELECT proxy_id,config_id FROM proxy_snapshots")
	if err != nil {
		return err
	}
	defer rs.Close()
	for rs.Next() {
		var k assignment
		if err := rs.Scan(&k.id, &k.key); err != nil {
			return err
		}
		if !history[k] {
			return fmt.Errorf("proxy history newer than published snapshot")
		}
		delete(history, k)
	}
	if err := rs.Err(); err != nil {
		return err
	}
	if len(history) > 0 {
		return fmt.Errorf("missing proxy history")
	}
	log := slog.Info
	if nearSnapshotCapacity(rows, len(image), source) {
		log = slog.Warn
	}
	log("activation snapshot capacity", "rows", rows, "encoded_bytes", len(image), "source_bytes", source)
	return nil
}

func nearSnapshotCapacity(rows, encoded int, source int64) bool {
	return rows >= access.MaxRows*8/10 || encoded >= access.MaxBytes*8/10 || source >= access.MaxSourceBytes*8/10
}
