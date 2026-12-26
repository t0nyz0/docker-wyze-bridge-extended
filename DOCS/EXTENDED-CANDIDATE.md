# Extended 5.7.0-extended.5 · preview

Based on Extended 5.7.0-extended.4 (a441e19). See the changelog for subsequent live validation and downgrade precautions.

## Changes for review

- Reconnect from a dashboard tile. Stop persists by camera MAC until Start or Reconnect. Battery tiles and scheduled snapshots avoid waking sleeping cameras unless configured.
- Camera settings now include a Bridge tab. Saved settings override environment defaults until reset. WebUI and MQTT audio changes persist. Back up the state file before trying this candidate.
- Pan v3 directions follow the picture flip. ONVIF serializes moves and retries failed stops. Lake pan cameras can use live controls. Existing Bulb Cam Pan UID 3 audio and gated siren routing remain in place.
- Cam Pan Duo uses Gwell and exposes two lens streams. Gwell settings support readback and per-lens night vision updates. Discovery spacing and video color handling changed. Doorbell Duo and OG 3X also prefer Gwell.
- Generic alert downloads use the media signature and reject files over 100 MiB. Bulb Cam and Floodlight v2 brightness use the camera's 255-step scale. V4 keeps its percentage scale.

## Defaults and opt-ins

- TUTK_REMOTE defaults to false. Enable only for remote DTLS lookup. This can contact the vendor's servers.
- RTSP_URL_<CAM> selects a camera's own RTSP service when audio is enabled. Treat the URL as a credential. Use rtsps for certificate validation. Only explicit rtspx permits a self-signed connection without verification.
- MODEL_OVERRIDES=ME_DB1:lake_codec=h264 is experimental. The Lake default remains H.265. Pan v4 remains video-only. The independent relay and Extended recovery guard are unchanged.
- SPLIT_LENSES=false disables automatic lens streams. PTZ_INVERT_<CAM> accepts yes, no or follow. AUTO_WAKE_<CAM> controls automatic wake. Per-device ONVIF ports and full-size H.264 substreams require explicit configuration.

## Validation and limits

All 24 Go packages passed normally and with the race detector, plus vet, both HA add-on checks and 17 WebUI tests. Five patched engine packages passed race checks on an internal Docker network. WebRTC needs a network interface for the ICE test.

The isolated linux/amd64 image served the WebUI and decoded 16 frames each of synthetic 3840x2160 HEVC and relayed 1920x1080 H.264. A 640x720 stacked fixture produced two 640x360 lens streams. Cloud authentication was unavailable by design.

During isolated testing, no actual cameras, credentials, motors, sirens, cloud commands, HomeKit, HA installation or internet camera connections were tested. Hardware validation remains open for new model-specific routes, especially Duo lens order and color, per-lens controls, Pan v3 movement, battery wake behavior, lighting, native RTSP, remote TUTK and ME_DB1 video. No physical resolution recovery claim.

## Provenance

Selective AGPLv3 adaptations from Marc Brooks and contributors to IDisposable/docker-wyze-bridge through 957d6d5cb9b87d58ad5bc75462f0bbb99c770623. Source commits are recorded in the candidate's Git history. Gwell attribution is in internal/gwell/upstream/README.md.

The base engine remains IDisposable/go2rtc b8b47131def38d7a1553bbcdcbb95e4f038eb753 with the original Extended media patch. The additional controls patch draws on 79df8da, 32cee65, cfd103f, fdd0cf1, e0d813f and Den Irkhin's d3ae720afffd589806ba391e4fb0b656eed6a3d0. The bridge pin change f86f11b pointed to merge 0cc34d1. Unrelated engine authentication, doorbell resolution and session selection changes were excluded.
