package store

import (
	"context"
	"errors"
	"net"
	"strconv"

	"google.golang.org/protobuf/proto"

	pb "omny.dev/proto/proxy/v1"
)

func (p *Postgres) SaveProxySnapshot(ctx context.Context, id uint64, cfg *pb.ProxyConfig) error {
	b, err := proto.MarshalOptions{Deterministic: true}.Marshal(cfg)
	if err != nil {
		return err
	}
	tag, err := p.pool.Exec(ctx, "INSERT INTO proxy_snapshots(proxy_id,config_id,body) VALUES($1,$2,$3) ON CONFLICT DO NOTHING", id, cfg.ConfigId, b)
	if err != nil || tag.RowsAffected() > 0 {
		return err
	}
	var same bool
	err = p.pool.QueryRow(ctx, "SELECT body=$3 FROM proxy_snapshots WHERE proxy_id=$1 AND config_id=$2", id, cfg.ConfigId, b).Scan(&same)
	if err == nil && !same {
		return errors.New("proxy snapshot hash collision")
	}
	return err
}

func (p *Postgres) ProxySnapshot(ctx context.Context, id uint64, version string) (*pb.ProxyConfig, error) {
	var body []byte
	err := p.pool.QueryRow(ctx, "SELECT body FROM proxy_snapshots WHERE proxy_id=$1 AND config_id=$2", id, version).Scan(&body)
	if err != nil {
		return nil, err
	}
	cfg := new(pb.ProxyConfig)
	return cfg, proto.Unmarshal(body, cfg)
}

// Чтение основного адреса агента для назначенных хостов.
func (p *Postgres) AgentEndpoints(ctx context.Context, ids []int64) (map[uint64]string, error) {
	rows, err := p.pool.Query(ctx, `SELECT hostid,CASE WHEN useip=1 THEN ip ELSE dns END,port FROM interface WHERE hostid=ANY($1) AND type=1 AND main=1 ORDER BY hostid,interfaceid`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[uint64]string)
	for rows.Next() {
		var id uint64
		var host, port string
		if err := rows.Scan(&id, &host, &port); err != nil {
			return nil, err
		}
		n, err := strconv.ParseUint(port, 10, 16)
		if err != nil || n == 0 || host == "" || out[id] != "" {
			return nil, errors.New("invalid or ambiguous main agent interface")
		}
		out[id] = net.JoinHostPort(host, port)
	}
	return out, rows.Err()
}
