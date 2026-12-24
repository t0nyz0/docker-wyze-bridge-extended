package camera

import "context"

// SetAudio turns name's audio on or off. TUTK reads the setting from its URL.
// Bulb Cam Pan negotiates audio when its Lake session starts.
func (m *Manager) SetAudio(ctx context.Context, name string, on bool) {
	cam := m.GetCamera(name)
	if cam == nil {
		return
	}
	before := cam.GetAudioOn()
	cam.SetAudioOn(on)
	m.log.Info().Str("cam", name).Bool("audio", on).Msg("audio set")
	if before == on || cam.GetState() != StateStreaming {
		return
	}
	if _, protocol := m.streamSourceFor(cam); protocol != "tutk" && !(protocol == "lake" && cam.GetInfo().IsBulbCamPan()) {
		return
	}
	go2rtc := m.go2rtcClient()
	if go2rtc == nil {
		return
	}
	m.registerStream(ctx, go2rtc, cam)
	if cam.GetState() == StateStreaming && m.onStreamRestart != nil {
		reason := "audio off"
		if on {
			reason = "audio on"
		}
		m.onStreamRestart(cam, reason)
	}
}
