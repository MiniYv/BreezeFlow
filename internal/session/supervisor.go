package session

import (
	"context"
	"errors"
	"io"
	"sync"
	"sync/atomic"
	"time"

	"obrt/internal/obs"
)

type Handler func(ctx context.Context, conn Conn) error

type Stats struct {
	Accepted  int64 `json:"accepted"`
	Failed    int64 `json:"failed"`
	Active    int64 `json:"active"`
	AcceptErr int64 `json:"acceptErrors"`
}

type Supervisor struct {
	ep     Endpoint
	log    *obs.Logger
	be     *Backoff
	wg     sync.WaitGroup
	active int64
	accept int64
	fail   int64
	aerr   int64
}

func NewSupervisor(ep Endpoint, log *obs.Logger) *Supervisor {
	if log != nil {
		log = log.Scope("session")
	}
	return &Supervisor{ep: ep, log: log, be: NewBackoff()}
}

func (s *Supervisor) Addr() string { return s.ep.Addr() }

func (s *Supervisor) Stats() Stats {
	return Stats{
		Accepted:  atomic.LoadInt64(&s.accept),
		Failed:    atomic.LoadInt64(&s.fail),
		Active:    atomic.LoadInt64(&s.active),
		AcceptErr: atomic.LoadInt64(&s.aerr),
	}
}

func (s *Supervisor) Run(ctx context.Context, h Handler) error {
	defer s.ep.Close()
	for {
		if ctx.Err() != nil {
			s.wg.Wait()
			return nil
		}
		conn, err := s.ep.Accept(ctx)
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, io.EOF) || errors.Is(err, context.Canceled) {
				s.wg.Wait()
				return nil
			}
			atomic.AddInt64(&s.aerr, 1)
			if s.log != nil {
				s.log.Warnf("accept failed: %v", err)
			}
			select {
			case <-ctx.Done():
			case <-time.After(s.be.Next()):
			}
			continue
		}
		s.be.Reset()
		atomic.AddInt64(&s.accept, 1)
		atomic.AddInt64(&s.active, 1)
		if s.log != nil {
			s.log.Infof("session accepted remote=%s", conn.Remote())
		}
		s.wg.Add(1)
		go func(c Conn) {
			defer s.wg.Done()
			stopWatch := make(chan struct{})
			go func() {
				select {
				case <-ctx.Done():
					_ = c.Close()
				case <-stopWatch:
				}
			}()
			defer close(stopWatch)
			defer func() {
				atomic.AddInt64(&s.active, -1)
				_ = c.Close()
			}()
			if herr := h(ctx, c); herr != nil && !errors.Is(herr, io.EOF) && ctx.Err() == nil {
				atomic.AddInt64(&s.fail, 1)
				if s.log != nil {
					s.log.Warnf("session ended with error remote=%s: %v", c.Remote(), herr)
				}
			} else if s.log != nil {
				s.log.Infof("session closed remote=%s", c.Remote())
			}
		}(conn)
	}
}
