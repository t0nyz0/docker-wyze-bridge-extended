package lake

import (
	"context"
	"sync"

	"github.com/IDisposable/docker-wyze-bridge/internal/wyzectl"
)

// Actor runs an action on a camera. *Session has it.
type Actor interface {
	Action(action string, params any) error
}

// Remote controls Lake cameras through their live sessions. A camera with no
// viewer has no session, and each command returns wyzectl.ErrCameraOffline.
type Remote struct {
	mu       sync.Mutex
	sessions map[string]*attached
}

type attached struct{ actor Actor }

// Attach registers the live session of cam until release runs. The newest session
// of a camera gets the commands.
func (r *Remote) Attach(cam string, a Actor) (release func()) {
	entry := &attached{a}
	r.mu.Lock()
	if r.sessions == nil {
		r.sessions = make(map[string]*attached)
	}
	r.sessions[cam] = entry
	r.mu.Unlock()
	return func() {
		r.mu.Lock()
		if r.sessions[cam] == entry {
			delete(r.sessions, cam)
		}
		r.mu.Unlock()
	}
}

func (r *Remote) do(cam, action string, params any) error {
	r.mu.Lock()
	entry := r.sessions[cam]
	r.mu.Unlock()
	if entry == nil {
		return wyzectl.ErrCameraOffline
	}
	return entry.actor.Action(action, params)
}

// SetSiren starts or stops the siren.
func (r *Remote) SetSiren(ctx context.Context, cam string, on bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if on {
		return r.do(cam, "siren::siren-on", object{})
	}
	return r.do(cam, "siren::siren-off", object{})
}
