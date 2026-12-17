// Run separately from the receiver with temporary operator credentials.
package main

import (
	"context"
	"log"
	"os"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"omny.dev/logs/internal/ingest"
)

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	open := func(key string) *pgxpool.Pool {
		dsn := os.Getenv(key)
		if dsn == "" {
			log.Fatal(key + " required")
		}
		db, err := pgxpool.New(ctx, dsn)
		if err != nil {
			log.Fatal("invalid " + key)
		}
		return db
	}
	server := open("SERVER_ADMIN_DSN")
	defer server.Close()
	logs := open("LOGS_ADMIN_DSN")
	defer logs.Close()
	if err := ingest.Activate(ctx, server, logs); err != nil {
		log.Fatal(err)
	}
	log.Print("namespace verified and installed")
}
