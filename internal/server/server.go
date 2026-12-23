// Package server answers clients that speak the Redis protocol.
package server

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"sync"
	"time"

	"github.com/thirathawat/kv-server/internal/store"
)

// Server runs the commands of its clients on a store.
type Server struct {
	store  *store.Store
	logger *slog.Logger
}

// New returns a server for the data in s. It logs connection problems to logger.
func New(s *store.Store, logger *slog.Logger) *Server {
	return &Server{store: s, logger: logger}
}

// acceptRetryDelay gives the system time to free resources, such as file
// descriptors, after a failed accept.
const acceptRetryDelay = 50 * time.Millisecond

// Serve answers the clients that connect to listener until ctx is canceled, or
// until the listener closes, which is an error. Before it returns, it closes the
// listener, lets running commands finish, and disconnects the clients.
func (s *Server) Serve(ctx context.Context, listener net.Listener) error {
	defer context.AfterFunc(ctx, func() { listener.Close() })()
	defer listener.Close()
	var clients sync.WaitGroup
	defer clients.Wait()
	clientsCtx, disconnect := context.WithCancel(ctx)
	defer disconnect()
	for {
		conn, err := listener.Accept()
		if ctx.Err() != nil {
			if err == nil {
				conn.Close()
			}
			return nil
		}
		if errors.Is(err, net.ErrClosed) {
			return err
		}
		if err != nil {
			s.logger.Error("accept connection", "error", err)
			time.Sleep(acceptRetryDelay)
			continue
		}
		clients.Go(func() {
			if err := s.serveConn(clientsCtx, conn); err != nil {
				s.logger.Info("lose connection", "client", conn.RemoteAddr(), "error", err)
			}
		})
	}
}
