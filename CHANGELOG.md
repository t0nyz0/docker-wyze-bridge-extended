# Extended changelog

## 5.7.0-extended.4 · Linux/amd64 preview · Bulb Cam Pan

- Negotiate Lake audio for HL_BCP only. Subscribe to UID 3 with its
  advertised SSRC whether it arrives before or after video. Leave audio
  inactive when disabled or missing. Restart an active Bulb Cam Pan
  stream on an audio setting change.
- Route authenticated WebUI/API and MQTT siren requests through the
  attached Lake session. Retain the SIREN_ENABLED gate and support both
  on and off. Do not fall back to cloud commands on this model.
- Preserve Pan v4 video-only behavior, resolution checks, the pinned
  go2rtc build and the independent H.264 relay.

Adapted under AGPLv3 from Marc Brooks (IDisposable), docker-wyze-bridge.
The [5.9.0 release](https://github.com/IDisposable/docker-wyze-bridge/commit/98e7a2360890f97ee99d691d8e3c2466d43c6c07)
includes the [Bulb fixes](https://github.com/IDisposable/docker-wyze-bridge/commit/37f1e462ba33c92d2d053b4a692a4eb396b7f42e),
[Lake audio](https://github.com/IDisposable/docker-wyze-bridge/commit/c0482cac0969635fc6aa8e52e8b4dd5a5700b758)
and [session controls](https://github.com/IDisposable/docker-wyze-bridge/commit/b324fb45e6c6eb5cd6ecdb53bc3043d90922b122).
Thanks to Bryan Seitz (seitzbg) for the earlier [Bulb Cam Pan work](https://github.com/t0nyz0/docker-wyze-bridge-extended/pull/2).

### Isolated verification

- Go 1.27.5 passed all 24 packages including Home Assistant add-on
  validation, plus go vet and race checks for lake, camcmd, camera,
  webui and mqtt. All 11 WebUI JavaScript tests passed.
- Synthetic gateway tests covered audio ordering, absent and disabled
  audio, SDP and subscription selection, and sealed mock siren actions.
  HTTP and MQTT tests covered access gates, routing and session lifetime.
- The local Docker build started with networking disabled. Its health
  check passed and ffprobe decoded 11 HEVC frames at 2560x1440 over
  loopback RTSP from a synthetic extra stream.
- Physical audio, Frigate recording, siren operation and recovery from
  360p remain unverified on this branch. The synthetic video stream
  exercised the embedded media server independently of Lake signaling.

The deployed feature commit passed checks on three cameras, including native 4K Pan v4 video and the independent 1080p H.264 relay.
