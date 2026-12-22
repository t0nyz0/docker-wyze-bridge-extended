package main

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"github.com/IDisposable/docker-wyze-bridge/internal/camera"
	"github.com/IDisposable/docker-wyze-bridge/internal/go2rtcmgr"
)

func TestWatchedLakeProducer(t *testing.T) {
	var stream = go2rtcmgr.StreamInfo{
		Consumers: []go2rtcmgr.ConsumerInfo{{}},
		Producers: []go2rtcmgr.ProducerInfo{{
			ID: 5, FormatName: "webrtc/lake",
			Receivers: []go2rtcmgr.ReceiverInfo{{Codec: go2rtcmgr.CodecInfo{Type: "video"}}},
		}},
	}
	if id := stream.WatchedLakeProducerID(); id != 5 {
		t.Fatalf("active Lake producer ID = %d", id)
	}
	stream.Consumers = nil
	if id := stream.WatchedLakeProducerID(); id != 0 {
		t.Fatalf("idle Lake producer ID = %d", id)
	}
	stream.Consumers = []go2rtcmgr.ConsumerInfo{{}}
	stream.Producers[0].FormatName = "rtsp"
	if id := stream.WatchedLakeProducerID(); id != 0 {
		t.Fatalf("non-Lake producer ID = %d", id)
	}
}

func TestLakeResolutionWarnsOnceAndRecovers(t *testing.T) {
	var output bytes.Buffer
	log := zerolog.New(&output)
	var state lakeResolutionState
	start := time.Unix(0, 0)
	low := lakeFrameSize{640, 360}
	full := lakeFrameSize{3840, 2160}
	if state.report(log, lakeResolutionSource{producerID: 1}, start, low, full) || state.report(log, lakeResolutionSource{producerID: 1}, start.Add(time.Minute), low, full) {
		t.Fatal("retry started during startup grace")
	}
	if state.report(log, lakeResolutionSource{producerID: 1}, start.Add(3*time.Minute), low, full) || state.warning {
		t.Fatal("one low sample was treated as sustained")
	}
	if !state.report(log, lakeResolutionSource{producerID: 1}, start.Add(6*time.Minute), low, full) {
		t.Fatal("sustained low resolution did not become eligible")
	}
	state.recordAttempt(start.Add(6 * time.Minute))
	if state.report(log, lakeResolutionSource{producerID: 1}, start.Add(7*time.Minute), low, full) {
		t.Fatal("retried within the two-minute gap")
	}
	state.report(log, lakeResolutionSource{producerID: 1}, start.Add(8*time.Minute), full, full)
	state.report(log, lakeResolutionSource{producerID: 1}, start.Add(9*time.Minute), full, full)
	if state.warning || state.lowSamples != 0 || state.incidentAttempts != 0 {
		t.Fatal("healthy frame did not clear the warning and incident budget")
	}
	if strings.Count(output.String(), "below the expected size") != 1 ||
		strings.Count(output.String(), "resolution recovered") != 1 {
		t.Fatalf("unexpected transitions: %s", output.String())
	}
}

func TestLakeResolutionRetriesStayBoundedAcrossRestartAndRecovery(t *testing.T) {
	log := zerolog.Nop()
	var state lakeResolutionState
	now := time.Unix(0, 0)
	low := lakeFrameSize{640, 360}
	full := lakeFrameSize{3840, 2160}
	eligible := func(id uint32) bool {
		state.miss()
		for range 2 {
			if state.report(log, lakeResolutionSource{producerID: id}, now, low, full) {
				t.Fatal("retried without two post-grace samples")
			}
			now = now.Add(3 * time.Minute)
		}
		return state.report(log, lakeResolutionSource{producerID: id}, now, low, full)
	}
	for id := uint32(1); id <= lakeResolutionMaxRetries; id++ {
		if !eligible(id) {
			t.Fatalf("producer %d did not get its retry", id)
		}
		state.recordAttempt(now)
	}
	if eligible(4) {
		t.Fatal("fourth producer reset the incident retry budget")
	}
	state.report(log, lakeResolutionSource{producerID: 4}, now, full, full)
	if eligible(5) {
		t.Fatal("one healthy frame reset the rolling-hour budget")
	}
	now = now.Add(time.Hour)
	if !eligible(6) {
		t.Fatal("recovered incident remained blocked after the retry window")
	}
	for range lakeResolutionMaxRetries {
		state.recordAttempt(now)
	}
	now = now.Add(time.Hour)
	if eligible(7) {
		t.Fatal("elapsed time reset a continuously low incident")
	}
}

func TestLakeResolutionRequiresFreshEvidenceWhenProducerIDIsReused(t *testing.T) {
	log := zerolog.Nop()
	var state lakeResolutionState
	var mgr camera.Manager
	var cam camera.Camera
	start := time.Unix(0, 0)
	low := lakeFrameSize{640, 360}
	full := lakeFrameSize{3840, 2160}
	first := lakeResolutionSource{producerID: 9, observation: mgr.ObserveLakeResolution(&cam)}
	state.report(log, first, start, low, full)
	state.report(log, first, start.Add(3*time.Minute), low, full)
	state.recordAttempt(start.Add(3 * time.Minute))

	mgr.SetGo2RTCAPI(nil)
	reused := lakeResolutionSource{producerID: 9, observation: mgr.ObserveLakeResolution(&cam)}
	if state.report(log, reused, start.Add(6*time.Minute), low, full) ||
		state.report(log, reused, start.Add(9*time.Minute), low, full) {
		t.Fatal("a replacement engine inherited the previous producer's grace or low evidence")
	}
	if state.incidentAttempts != 1 || len(state.attempts) != 1 {
		t.Fatal("replacement engine reset the retry budget")
	}
	if !state.report(log, reused, start.Add(12*time.Minute), low, full) {
		t.Fatal("replacement engine did not qualify on two fresh low samples")
	}
}
