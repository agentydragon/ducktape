// Command recordmove operates on one pair of service databases.
package main

import (
	"context"
	"database/sql"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/agentydragon/ducktape/agentplane/environments/internal/recordstore"
	"github.com/agentydragon/ducktape/agentplane/postgres"
)

func open(ctx context.Context, raw, name string) (*sql.DB, error) {
	db, err := postgres.Open(ctx, raw, 1, 0)
	if err != nil {
		return nil, err
	}
	var actual string
	if err := db.QueryRowContext(ctx, "SELECT current_database()").Scan(&actual); err != nil || actual != name {
		db.Close()
		return nil, fmt.Errorf("cannot verify %s", name)
	}
	return db, nil
}

func run(ctx context.Context, phase string) error {
	raw := os.Getenv("AGENTPLANE_SESSIONS_DISPATCHER_DATABASE_URL")
	dst, err := open(ctx, raw, "session_dispatcher")
	if err != nil {
		return err
	}
	defer dst.Close()
	if phase == "prepare" {
		return recordstore.Prepare(ctx, raw)
	}
	src, err := open(ctx, os.Getenv("AGENTPLANE_ENVIRONMENTS_DATABASE_URL"), "environments")
	if err != nil {
		return err
	}
	defer src.Close()
	switch phase {
	case "copy":
		return recordstore.Copy(ctx, src, dst)
	case "cutover":
		return recordstore.Cutover(ctx, src, dst)
	case "abort":
		return recordstore.Abort(ctx, src, dst)
	default:
		return fmt.Errorf("unknown phase")
	}
}

func main() {
	phase := flag.String("phase", "", "prepare, copy, cutover or abort")
	budget := flag.Duration("timeout", 0, "required phase deadline (maximum 1m for cutover or abort)")
	flag.Parse()
	if *budget <= 0 || ((*phase == "cutover" || *phase == "abort") && *budget > time.Minute) || flag.NArg() != 0 {
		flag.Usage()
		os.Exit(2)
	}
	ctx, cancel := context.WithTimeout(context.Background(), *budget)
	err := run(ctx, *phase)
	cancel()
	if err != nil {
		// Connection and row conversion errors can include credentials or records.
		fmt.Fprintf(os.Stderr, "move failed (%T); check both schema states before retrying\n", err)
		os.Exit(1)
	}
}
