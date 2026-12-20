// The Go side of the goq bridge: one atomic call per exchange, answered over
// the goq IPC pipe. Everything decision-shaped lives here; the goq c-archive
// inside QQ maps a name to one atomic native call.
package qq

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// Call is one atomic QQ API call, executed inside QQ and answered in the same
// exchange. The value comes back as JSON text.
type Call struct {
	name string
	args []any
	svc  *Service
}

// Call starts an atomic call. args are JSON-serialisable; the goq side spreads
// them positionally.
func (s *Service) Call(name string, args ...any) *Call {
	return &Call{name: name, args: args, svc: s}
}

// Do performs the call and decodes its result into out, when out is non-nil.
func (c *Call) Do(ctx context.Context, out any) error {
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(250 * time.Millisecond):
			}
		}
		err := c.do(ctx, out)
		if err == nil {
			return nil
		}
		lastErr = err
		if !isNotReady(err) {
			return err
		}
	}
	return lastErr
}

// isNotReady reports whether a failure looks like QQ's services still starting.
func isNotReady(err error) bool {
	s := err.Error()
	return strings.Contains(s, "Cannot convert undefined or null") ||
		strings.Contains(s, "msg service is nullptr")
}

// do runs one atomic call over the goq IPC pipe.
func (c *Call) do(ctx context.Context, out any) error {
	if c.svc == nil || c.svc.goq == nil {
		return errGoqUnavailable
	}
	uin := c.svc.goqUIN
	data, err := c.svc.goq.Call(ctx, uin, c.name, c.args)
	if err != nil {
		return fmt.Errorf("%s: %w", c.name, err)
	}
	if out != nil && len(data) > 0 {
		return json.Unmarshal(data, out)
	}
	return nil
}
