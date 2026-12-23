package server

import (
	"context"
	"errors"
	"io"
	"net"
	"time"

	"github.com/thirathawat/kv-server/internal/resp"
)

// shutdownGrace is how long a client can take to receive its last replies after
// the server starts to stop.
const shutdownGrace = time.Second

// serveConn runs the requests from conn in order until the client leaves, breaks
// the protocol, or quits, or until ctx is canceled. Then it closes conn.
func (s *Server) serveConn(ctx context.Context, conn net.Conn) error {
	defer conn.Close()
	defer context.AfterFunc(ctx, func() {
		now := time.Now()
		if err := errors.Join(conn.SetReadDeadline(now), conn.SetWriteDeadline(now.Add(shutdownGrace))); err != nil {
			conn.Close()
		}
	})()

	stream := &replyStream{conn: conn}
	client := &session{id: s.lastClientID.Add(1), store: s.store, password: s.password, loggedIn: s.password == ""}
	err := client.answer(resp.NewReader(stream), stream)
	err = errors.Join(err, stream.flush())
	if ctx.Err() != nil {
		return nil
	}
	return err
}

// answer runs requests and queues their replies until the client leaves, breaks
// the protocol, or quits.
func (s *session) answer(requests *resp.Reader, replies *replyStream) error {
	for !s.quitting {
		request, err := requests.ReadRequest(s.limits())
		if errors.Is(err, io.EOF) {
			return nil
		}
		if errors.Is(err, resp.ErrProtocol) {
			return replies.send(failure(err))
		}
		if err != nil {
			return err
		}
		if err := replies.send(s.run(request)); err != nil {
			return err
		}
		if !s.loggedIn {
			// Clients without the password can't fill the memory with queues.
			if err := replies.flush(); err != nil {
				return err
			}
		}
	}
	return nil
}

// loginLimits keep clients without the password from filling the memory.
var loginLimits = resp.Limits{Arguments: 10, Size: 16 << 10}

func (s *session) limits() resp.Limits {
	if s.loggedIn {
		return resp.MaxLimits
	}
	return loginLimits
}

// replyStream queues replies so that pipelined requests don't need a write each.
// Reading from it first sends the queue, because the client might wait for those
// replies before it sends more.
type replyStream struct {
	conn    net.Conn
	pending []byte
}

// maxPending is the size of the queue, in bytes, that is sent without waiting for
// the next read.
const maxPending = 64 << 10

func (r *replyStream) send(reply resp.Value) error {
	r.pending = reply.AppendTo(r.pending)
	if len(r.pending) < maxPending {
		return nil
	}
	return r.flush()
}

func (r *replyStream) flush() error {
	if len(r.pending) == 0 {
		return nil
	}
	_, err := r.conn.Write(r.pending)
	r.pending = r.pending[:0]
	if cap(r.pending) > 2*maxPending {
		r.pending = nil
	}
	return err
}

// Read implements io.Reader.
func (r *replyStream) Read(b []byte) (int, error) {
	if err := r.flush(); err != nil {
		return 0, err
	}
	return r.conn.Read(b)
}
