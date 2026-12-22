package camera

import (
	"context"
	"time"
)

// LakeResolutionObservation binds a decoded sample to the registration and
// engine that existed before it was captured.
type LakeResolutionObservation struct {
	camera   *Camera
	revision streamRevision
}

func (m *Manager) ObserveLakeResolution(cam *Camera) LakeResolutionObservation {
	return LakeResolutionObservation{camera: cam, revision: m.streamRevision(cam)}
}

// RetryLakeResolution reconnects the observed stream only if its original
// producer still has viewers. The attempt is reported even if registration
// fails, so a failing engine cannot evade the caller's retry budget.
func (m *Manager) RetryLakeResolution(ctx context.Context, observation LakeResolutionObservation, producerID uint32) (attempted, restarted bool) {
	cam := observation.camera
	go2rtc := m.go2rtcClient()
	if cam == nil || go2rtc == nil || producerID == 0 || cam.streams.stopped.Load() ||
		!cam.GetInfo().IsLakeStreamer() || m.streamRevision(cam) != observation.revision {
		return false, false
	}

	info, err := go2rtc.GetStreamInfo(ctx, cam.Name())
	if err != nil || info.WatchedLakeProducerID() != producerID || ctx.Err() != nil ||
		m.go2rtcClient() != go2rtc || m.streamRevision(cam) != observation.revision ||
		cam.streams.stopped.Load() {
		return false, false
	}
	// Keep the engine revision stable through the final camera guard and PUT.
	// HealthCheck takes these locks in the same engine-before-camera order.
	m.engineMu.RLock()
	attempted, restarted = m.registerStreamWhen(ctx, go2rtc, cam, &observation.revision, func() bool {
		if m.go2rtcClient() != go2rtc || m.streamRevision(cam) != observation.revision {
			return false
		}
		api, _ := m.claimRestart(cam, time.Now(), frozenRestartGap)
		return api == go2rtc
	})
	m.engineMu.RUnlock()
	if restarted && m.onStreamRestart != nil {
		m.onStreamRestart(cam, "low decoded Lake resolution")
	}
	return attempted, restarted
}
