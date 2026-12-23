// Package server answers clients that speak the Redis protocol.
package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/thirathawat/kv-server/internal/resp"
	"github.com/thirathawat/kv-server/internal/store"
)

// Server runs the commands of its clients on a store.
type Server struct {
	store    *store.Store
	password string
	logger   *slog.Logger
	// lastClientID is the ID of the newest client.
	lastClientID atomic.Int64
}

// New returns a server for the data in s. Clients must log in with password, unless
// it's empty. The server logs connection problems to logger.
func New(s *store.Store, password string, logger *slog.Logger) *Server {
	return &Server{store: s, password: password, logger: logger}
}

// acceptRetryDelay gives the system time to free resources, such as file
// descriptors, after a failed accept.
const acceptRetryDelay = 50 * time.Millisecond

// Serve answers the clients that connect to listener until ctx is canceled, or
// until the listener closes, which is an error. Before it returns, it closes the
// listener, lets running commands finish, and disconnects the clients.
//
// Serve refuses clients that would leave too few file descriptors for the store. If
// the process can't have enough of them for any client, it returns an error.
func (s *Server) Serve(ctx context.Context, listener net.Listener) error {
	defer context.AfterFunc(ctx, func() { listener.Close() })()
	defer listener.Close()
	limit, err := maxClients()
	if err != nil {
		return err
	}
	var connected atomic.Int64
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
		if connected.Load() == int64(limit) {
			s.refuse(conn)
			continue
		}
		connected.Add(1)
		clients.Go(func() {
			defer connected.Add(-1)
			if err := s.serveConn(clientsCtx, conn); err != nil {
				s.logger.Info("lose connection", "client", conn.RemoteAddr(), "error", err)
			}
		})
	}
}

// reservedFiles is the number of file descriptors that clients can't use. Without
// them, the store can't save its data.
const reservedFiles = 32

// maxClients returns how many clients can connect at the same time.
func maxClients() (int, error) {
	var files syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_NOFILE, &files); err != nil {
		return 0, err
	}
	if files.Cur <= reservedFiles {
		return 0, fmt.Errorf("the limit of %d open files is too low, need more than %d", files.Cur, reservedFiles)
	}
	return int(min(files.Cur, math.MaxInt32)) - reservedFiles, nil
}

// refuse tells a client that there are too many, and closes its connection.
func (s *Server) refuse(conn net.Conn) {
	defer conn.Close()
	s.logger.Warn("refuse client, because too many are connected", "client", conn.RemoteAddr())
	reply := resp.Error("ERR max number of clients reached").AppendTo(nil)
	if _, err := conn.Write(reply); err != nil {
		s.logger.Info("lose connection", "client", conn.RemoteAddr(), "error", err)
	}
}
