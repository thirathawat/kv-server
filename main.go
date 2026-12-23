// Command kv-server is a key-value server that works with Redis clients.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"sync"
	"syscall"

	"github.com/thirathawat/kv-server/internal/journal"
	"github.com/thirathawat/kv-server/internal/server"
	"github.com/thirathawat/kv-server/internal/store"
)

type config struct {
	listen     string
	dir        string
	syncPolicy journal.SyncPolicy
	password   string // Empty if clients don't need to log in.
}

// passwordVariable is the environment variable for the password. A flag would show
// the password to other users of the system.
const passwordVariable = "KV_SERVER_PASSWORD"

func main() {
	cfg, err := parseConfig(os.Args[1:], os.Stderr)
	if errors.Is(err, flag.ErrHelp) {
		return
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "kv-server:", err)
		os.Exit(2)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	if err := run(ctx, cfg, logger); err != nil {
		logger.Error("stop", "error", err)
		os.Exit(1)
	}
}

// parseConfig reads command-line arguments and the environment. If the arguments ask
// for help, it writes the usage to output.
func parseConfig(args []string, output io.Writer) (config, error) {
	var cfg config
	flags := flag.NewFlagSet("kv-server", flag.ContinueOnError)
	// The caller reports errors, so only a request for help prints here.
	flags.SetOutput(io.Discard)
	flags.StringVar(&cfg.listen, "listen", "127.0.0.1:6379", "accept clients on this `host:port`")
	flags.StringVar(&cfg.dir, "dir", "kv-data", "keep the data in this `directory`")
	flags.TextVar(&cfg.syncPolicy, "sync", journal.EverySecond, "`when` to flush changes to disk: everysec, always, or no")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			flags.SetOutput(output)
			flags.Usage()
		}
		return config{}, err
	}
	if flags.NArg() > 0 {
		return config{}, fmt.Errorf("unexpected argument %q", flags.Arg(0))
	}
	password, ok := os.LookupEnv(passwordVariable)
	if ok && password == "" {
		return config{}, fmt.Errorf("%s is empty: set a password, or unset the variable to let clients in without one", passwordVariable)
	}
	cfg.password = password
	return cfg, nil
}

// run serves clients until ctx is canceled or the server fails.
func run(ctx context.Context, cfg config, logger *slog.Logger) error {
	data, err := store.Open(cfg.dir, cfg.syncPolicy, logger)
	if err != nil {
		return err
	}
	listener, err := net.Listen("tcp", cfg.listen)
	if err != nil {
		return errors.Join(err, data.Close())
	}
	logger.Info("accept clients", "keys", data.Len(), "address", listener.Addr().String())
	srv := server.New(data, cfg.password, logger)
	return errors.Join(serve(ctx, data, srv, listener), data.Close())
}

// serve answers clients and maintains data until ctx is canceled or one of them
// stops, and then stops both. If maintenance stops first, data.Close has the reason.
func serve(ctx context.Context, data *store.Store, srv *server.Server, listener net.Listener) error {
	ctx, cancel := context.WithCancel(ctx)
	var maintenance sync.WaitGroup
	defer maintenance.Wait()
	defer cancel()
	maintenance.Go(func() {
		defer cancel()
		data.Maintain(ctx)
	})
	return srv.Serve(ctx, listener)
}
