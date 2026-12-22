package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"slices"
	"time"

	"github.com/rs/zerolog"

	"github.com/IDisposable/docker-wyze-bridge/internal/camera"
	"github.com/IDisposable/docker-wyze-bridge/internal/go2rtcmgr"
	"github.com/IDisposable/docker-wyze-bridge/internal/wyzeapi"
)

const (
	lakeResolutionInterval    = 3 * time.Minute
	lakeResolutionTimeout     = 8 * time.Second
	lakeKeyframeWait          = 5 * time.Second
	lakeResolutionGrace       = 2 * time.Minute
	lakeResolutionRetryGap    = 2 * time.Minute
	lakeResolutionRetryWindow = time.Hour
	lakeResolutionMaxRetries  = 3
)

type lakeFrameSize struct {
	Width  int
	Height int
}

type lakeResolutionSource struct {
	producerID  uint32
	observation camera.LakeResolutionObservation
}

type lakeResolutionState struct {
	source           lakeResolutionSource
	firstSeen        time.Time
	sampled          bool
	lowSamples       int
	warning          bool
	exhausted        bool
	incidentAttempts int
	attempts         []time.Time
}

func monitorLakeResolution(ctx context.Context, manager *camera.Manager, go2rtc *go2rtcmgr.APIClient, log zerolog.Logger) {
	if _, err := exec.LookPath("ffprobe"); err != nil {
		log.Warn().Msg("Lake resolution check needs ffprobe")
		return
	}
	timer := time.NewTimer(lakeResolutionInterval)
	defer timer.Stop()
	states := map[*camera.Camera]lakeResolutionState{}
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			states = sampleLakeResolutions(ctx, manager, go2rtc, log, states)
			timer.Reset(lakeResolutionInterval)
		}
	}
}

func sampleLakeResolutions(ctx context.Context, manager *camera.Manager, go2rtc *go2rtcmgr.APIClient, log zerolog.Logger, previous map[*camera.Camera]lakeResolutionState) map[*camera.Camera]lakeResolutionState {
	current := make(map[*camera.Camera]lakeResolutionState)
	for _, cam := range manager.Cameras() {
		info := cam.GetInfo()
		if !info.IsLakeStreamer() {
			continue
		}
		state := previous[cam]
		if cam.Video() != camera.VideoLive {
			state.miss()
			current[cam] = state
			continue
		}
		name := cam.Name()
		cameraLog := log.With().Str("cam", name).Logger()
		observation := manager.ObserveLakeResolution(cam)
		id, size, err := sampleWatchedLakeResolution(ctx, go2rtc, name)
		switch {
		case id == 0 || observation != manager.ObserveLakeResolution(cam):
			state.miss()
		case err != nil:
			state.lowSamples = 0
			cameraLog.Debug().Msg("Lake keyframe resolution unavailable")
		default:
			now := time.Now()
			source := lakeResolutionSource{producerID: id, observation: observation}
			if state.report(cameraLog, source, now, size, expectedLakeFrameSize(info)) {
				retryCtx, cancel := context.WithTimeout(ctx, lakeResolutionTimeout)
				attempted, restarted := manager.RetryLakeResolution(retryCtx, observation, id)
				cancel()
				if attempted {
					state.recordAttempt(now)
					cameraLog.Info().Int("attempt", state.incidentAttempts).Bool("restarted", restarted).
						Msg("Lake low-resolution reconnect attempted")
				}
			}
		}
		current[cam] = state
	}
	return current
}

func sampleWatchedLakeResolution(ctx context.Context, go2rtc *go2rtcmgr.APIClient, name string) (uint32, lakeFrameSize, error) {
	ctx, cancel := context.WithTimeout(ctx, lakeResolutionTimeout)
	defer cancel()

	stream, err := go2rtc.GetStreamInfo(ctx, name)
	if err != nil {
		return 0, lakeFrameSize{}, err
	}
	id := stream.WatchedLakeProducerID()
	if id == 0 {
		return 0, lakeFrameSize{}, nil
	}
	data, err := go2rtc.GetVideoKeyframe(ctx, name, lakeKeyframeWait)
	if err != nil {
		return id, lakeFrameSize{}, err
	}
	stream, err = go2rtc.GetStreamInfo(ctx, name)
	if err != nil || stream.WatchedLakeProducerID() != id {
		return 0, lakeFrameSize{}, err
	}
	size, err := decodeLakeFrameSize(ctx, data)
	return id, size, err
}

func decodeLakeFrameSize(ctx context.Context, data []byte) (lakeFrameSize, error) {
	cmd := exec.CommandContext(ctx, "ffprobe", "-v", "error", "-err_detect", "explode",
		"-threads", "1", "-f", "mp4", "-i", "pipe:0", "-select_streams", "v:0",
		"-show_frames", "-show_entries", "frame=width,height", "-of", "json")
	cmd.Stdin = bytes.NewReader(data)
	out, err := cmd.Output()
	if err != nil {
		return lakeFrameSize{}, err
	}
	var decoded struct{ Frames []lakeFrameSize }
	if err := json.Unmarshal(out, &decoded); err != nil {
		return lakeFrameSize{}, err
	}
	if len(decoded.Frames) != 1 || decoded.Frames[0].Width <= 0 || decoded.Frames[0].Height <= 0 {
		return lakeFrameSize{}, errors.New("expected one decoded video frame with dimensions")
	}
	return decoded.Frames[0], nil
}

func expectedLakeFrameSize(info wyzeapi.CameraInfo) lakeFrameSize {
	target := wyzeapi.ModelSpecFor(info.Model).LakeResolution
	switch {
	case info.Model == "HL_PAN4" && (target == "" || target == "2k"):
		return lakeFrameSize{Width: 3840, Height: 2160}
	case info.Model == "HL_BCP" && target == "2.5k":
		return lakeFrameSize{Width: 2560, Height: 1440}
	default:
		// Measure other models and custom profiles without assuming their target.
		return lakeFrameSize{}
	}
}

func (s *lakeResolutionState) miss() {
	s.source = lakeResolutionSource{}
	s.lowSamples = 0
}

func (s *lakeResolutionState) recordAttempt(now time.Time) {
	s.attempts = append(s.attempts, now)
	s.incidentAttempts++
}

func (s *lakeResolutionState) report(log zerolog.Logger, source lakeResolutionSource, now time.Time, size, expected lakeFrameSize) bool {
	if s.source != source {
		s.source = source
		s.firstSeen = now
		s.lowSamples = 0
	}
	log = log.With().Int("width", size.Width).Int("height", size.Height).Logger()
	if !s.sampled {
		log.Info().Msg("Lake decoded resolution measured")
		s.sampled = true
	}
	if expected.Width == 0 {
		return false
	}
	if max(size.Width, size.Height) >= expected.Width && min(size.Width, size.Height) >= expected.Height {
		if s.warning {
			log.Info().Msg("Lake video resolution recovered")
		}
		s.lowSamples = 0
		s.warning = false
		s.exhausted = false
		s.incidentAttempts = 0
		return false
	}
	if now.Sub(s.firstSeen) < lakeResolutionGrace {
		return false
	}
	if s.lowSamples < 2 {
		s.lowSamples++
	}
	if s.lowSamples < 2 {
		return false
	}
	if !s.warning {
		log.Warn().Int("expected_width", expected.Width).Int("expected_height", expected.Height).
			Msg("Lake decoded video resolution is below the expected size")
		s.warning = true
	}
	s.attempts = slices.DeleteFunc(s.attempts, func(at time.Time) bool {
		return now.Sub(at) >= lakeResolutionRetryWindow
	})
	if s.incidentAttempts >= lakeResolutionMaxRetries || len(s.attempts) >= lakeResolutionMaxRetries {
		if !s.exhausted {
			log.Warn().Msg("Lake low-resolution retry limit reached")
			s.exhausted = true
		}
		return false
	}
	return len(s.attempts) == 0 || now.Sub(s.attempts[len(s.attempts)-1]) >= lakeResolutionRetryGap
}
