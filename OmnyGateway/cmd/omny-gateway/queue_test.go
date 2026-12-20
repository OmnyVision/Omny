package main

import (
	"context"
	"flag"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	bolt "go.etcd.io/bbolt"
)

func TestLegacyTrapQueueCLI(t *testing.T) {
	if os.Getenv("GATEWAY_CLI_CHILD") == "1" {
		os.Args = flag.Args()
		flag.CommandLine = flag.NewFlagSet("gateway", flag.ExitOnError)
		main()
		return
	}
	require := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	l, e := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	require(e)
	defer l.Close()
	dir := t.TempDir()
	path := filepath.Join(dir, "queue.db")
	cfg := filepath.Join(dir, "gateway.yaml")
	server := l.Addr().String()
	require(os.WriteFile(cfg, []byte("grpc_listen: "+server+"\ntraps:\n  server: "+server+"\n  queue_path: "+path+"\n"), 0600))
	run := func(code int, marker string, args ...string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, os.Args[0], append([]string{"-test.run=^TestLegacyTrapQueueCLI$", "--", "gateway", "-config", cfg}, args...)...)
		cmd.Env = append(os.Environ(), "GATEWAY_CLI_CHILD=1")
		out, err := cmd.CombinedOutput()
		if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != code || !strings.Contains(string(out), marker) || strings.Contains(string(out), "private-value") {
			t.Fatalf("%v %s", err, out)
		}
	}
	const status = "-trap-queue-status"
	adopt := "-adopt-legacy-traps=" + server
	run(1, "trap queue", status)
	run(1, "trap queue", adopt)
	if _, e := os.Stat(path); !os.IsNotExist(e) {
		t.Fatal("created queue")
	}
	db, e := bolt.Open(path, 0600, nil)
	require(e)
	require(db.Update(func(tx *bolt.Tx) error {
		p, e := tx.CreateBucket([]byte("pending"))
		if e != nil {
			return e
		}
		if e = p.SetSequence(1); e != nil {
			return e
		}
		return p.Put([]byte{0, 0, 0, 0, 0, 0, 0, 1}, []byte(`{"Source":"127.0.0.1","OID":"1.2","Sample":{"sample_id":"id","host":"h","key":"k","value":"private-value"}}`))
	}))
	require(db.Close())
	run(2, "one queue mode", status, adopt)
	run(2, "specify", status+"=false")
	run(1, "confirm", "-adopt-legacy-traps=")
	run(0, "pending=1 state=unbound", status)
	run(0, "bound", adopt)
	run(0, "pending=1 state=bound version=1", status)
	run(1, "requires", adopt)
	require(l.SetDeadline(time.Now().Add(50 * time.Millisecond)))
	conn, e := l.Accept()
	if e == nil {
		conn.Close()
		t.Fatal("unexpected offline traffic")
	}
	if ne, ok := e.(net.Error); !ok || !ne.Timeout() {
		t.Fatal(e)
	}
}
