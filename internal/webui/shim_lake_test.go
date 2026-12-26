package webui

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/rs/zerolog"

	"github.com/IDisposable/docker-wyze-bridge/internal/lake"
	"github.com/IDisposable/docker-wyze-bridge/internal/wyzeapi"
)

type fakeLake struct {
	actions   []string
	actionErr error
	err       error
	run       func(ctx context.Context) error
	closed    chan struct{}
	offer     string
	model     string
}

func (f *fakeLake) GetLakeSession(_ context.Context, _, model string) (*wyzeapi.LakeSession, error) {
	f.model = model
	return &wyzeapi.LakeSession{}, f.err
}

func (f *fakeLake) RenewLakeToken(context.Context, string, string, int) (string, error) {
	return "", nil
}

func (f *fakeLake) Action(action string, _ any) error {
	f.actions = append(f.actions, action)
	return f.actionErr
}
func (f *fakeLake) SetProperty(string, any) error { return nil }
func (f *fakeLake) Run(ctx context.Context) error { return f.run(ctx) }
func (f *fakeLake) Close()                        { close(f.closed) }

func dialLakeShim(t *testing.T, f *fakeLake, path string, header http.Header) (*Server, *websocket.Conn, *http.Response) {
	t.Helper()
	srv, _ := testServer(t)
	injectCam(srv, "pan4", "HL_PAN4")
	injectCam(srv, "bulb", "HL_BCP")
	f.closed = make(chan struct{})
	srv.lake = f
	srv.openLake = func(_ context.Context, _ *wyzeapi.LakeSession, sdp string, _ lake.Renewer, _ zerolog.Logger) (lakeSession, string, error) {
		f.offer = sdp
		return f, "the answer", nil
	}
	mux := http.NewServeMux()
	srv.registerRoutes(mux)
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	conn, resp, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(ts.URL, "http")+path, header)
	if err != nil {
		return srv, nil, resp
	}
	t.Cleanup(func() { _ = conn.Close() })
	return srv, conn, resp
}

func exchangeLakeOffer(t *testing.T, conn *websocket.Conn) lakeMessage {
	t.Helper()
	if err := conn.WriteJSON(lakeMessage{Type: "webrtc/offer", Value: "the offer"}); err != nil {
		t.Fatal(err)
	}
	var m lakeMessage
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	if err := conn.ReadJSON(&m); err != nil {
		t.Fatal(err)
	}
	return m
}

func waitFor(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		t.Fatal(what)
	}
}

// go2rtc closes the websocket when the last viewer leaves.
func TestShimLakeEndsWithGo2rtc(t *testing.T) {
	f := &fakeLake{run: func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }}
	_, conn, _ := dialLakeShim(t, f, "/internal/wyze/lake/pan4", nil)
	if m := exchangeLakeOffer(t, conn); m.Type != "webrtc/answer" || m.Value != "the answer" {
		t.Fatalf("reply %+v", m)
	}
	if f.offer != "the offer" || f.model != "HL_PAN4" {
		t.Errorf("offer %q model %q", f.offer, f.model)
	}
	select {
	case <-f.closed:
		t.Fatal("session closed while go2rtc is connected")
	case <-time.After(50 * time.Millisecond):
	}
	_ = conn.Close()
	waitFor(t, f.closed, "session still open after go2rtc left")
}

// The websocket closes with the Agora session, so go2rtc connects again.
func TestShimLakeEndsWithSession(t *testing.T) {
	end := make(chan struct{})
	f := &fakeLake{run: func(context.Context) error { <-end; return errors.New("camera left") }}
	_, conn, _ := dialLakeShim(t, f, "/internal/wyze/lake/pan4", nil)
	exchangeLakeOffer(t, conn)
	close(end)
	if _, _, err := conn.ReadMessage(); err == nil {
		t.Error("the websocket is still open")
	}
	waitFor(t, f.closed, "session not closed")
}

func TestShimLakeError(t *testing.T) {
	f := &fakeLake{err: errors.New("camera is offline")}
	_, conn, _ := dialLakeShim(t, f, "/internal/wyze/lake/pan4", nil)
	if m := exchangeLakeOffer(t, conn); m.Type != "error" || m.Value != "camera is offline" {
		t.Errorf("reply %+v", m)
	}
}

func TestShimLakeRefuses(t *testing.T) {
	for _, tc := range []struct {
		path   string
		header http.Header
		status int
	}{
		{"/internal/wyze/lake/missing", nil, http.StatusNotFound},
		{"/internal/wyze/lake/", nil, http.StatusNotFound},
		{"/internal/wyze/lake/pan4", http.Header{"Origin": {"http://example.com"}}, http.StatusForbidden},
	} {
		_, conn, resp := dialLakeShim(t, &fakeLake{}, tc.path, tc.header)
		if conn != nil || resp == nil || resp.StatusCode != tc.status {
			t.Errorf("%s: response %v, want %d", tc.path, resp, tc.status)
		}
	}
}

func TestShimLakeStopClosesExistingViewer(t *testing.T) {
	f := &fakeLake{run: func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }}
	srv, conn, _ := dialLakeShim(t, f, "/internal/wyze/lake/pan4", nil)
	if conn == nil {
		t.Fatal("signaling did not open")
	}
	if m := exchangeLakeOffer(t, conn); m.Type != "webrtc/answer" {
		t.Fatalf("reply %+v", m)
	}
	srv.camMgr.StopStream(context.Background(), "pan4")
	waitFor(t, f.closed, "camera session still running after Stop")
	if _, _, err := conn.ReadMessage(); err == nil {
		t.Error("signaling socket still open after Stop")
	}
}

func TestShimLakeStopClosesConnectionWaitingForOffer(t *testing.T) {
	f := &fakeLake{}
	srv, conn, _ := dialLakeShim(t, f, "/internal/wyze/lake/pan4", nil)
	if conn == nil {
		t.Fatal("signaling did not open")
	}
	srv.camMgr.StopStream(context.Background(), "pan4")
	_ = conn.SetReadDeadline(time.Now().Add(time.Second))
	if _, _, err := conn.ReadMessage(); err == nil {
		t.Error("signaling socket still open after Stop")
	} else if timeout, ok := err.(interface{ Timeout() bool }); ok && timeout.Timeout() {
		t.Error("signaling socket waited for an offer after Stop")
	}
}

func TestLakeAudioSelection(t *testing.T) {
	for _, tc := range []struct {
		model string
		on    bool
		want  int
	}{
		{"HL_BCP", true, 3}, {"HL_BCP", false, 0}, {"HL_PAN4", true, 0}, {"HL_PAN4", false, 0},
	} {
		srv, _ := testServer(t)
		f := &fakeLake{}
		srv.lake = f
		srv.openLake = func(_ context.Context, p *wyzeapi.LakeSession, _ string, _ lake.Renewer, _ zerolog.Logger) (lakeSession, string, error) {
			if p.AudioUID != tc.want {
				t.Errorf("%s audio=%t got UID %d, want %d", tc.model, tc.on, p.AudioUID, tc.want)
			}
			return f, "answer", nil
		}
		_, _, err := srv.startLake(t.Context(), wyzeapi.CameraInfo{Model: tc.model}, tc.on, "offer", zerolog.Nop())
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestBulbSirenHTTP(t *testing.T) {
	srv, _ := testServer(t)
	injectCam(srv, "bulb", "HL_BCP")
	cloud := &fakeCloud{}
	srv.cloud = cloud
	srv.auth = NewAuthMiddleware(true, "tester", "dummy", "")
	mux := http.NewServeMux()
	srv.registerRoutes(mux)
	post := func(prop, value string, authorized bool, want int) {
		t.Helper()
		r := httptest.NewRequest("POST", "/api/cameras/bulb/property", strings.NewReader(`{"property":"`+prop+`","value":"`+value+`"}`))
		if authorized {
			r.SetBasicAuth("tester", "dummy")
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("got %d %s, want %d", w.Code, w.Body, want)
		}
	}
	f := &fakeLake{}
	old := srv.LakeRemote().Attach("bulb", &fakeLake{}, true)
	detach := srv.LakeRemote().Attach("bulb", f, true)
	old()
	post("alarm", "on", true, 403)
	srv.cfg.SirenEnabled = true
	post("siren", "on", false, 401)
	post("alarm", "invalid", true, 400)
	post("siren", "on", true, 200)
	post("alarm", "off", true, 200)
	if strings.Join(f.actions, ",") != "siren::siren-on,siren::siren-off" {
		t.Fatal(f.actions)
	}
	f.actionErr = errors.New("mock write failed")
	post("siren", "off", true, 502)
	detach()
	post("alarm", "on", true, 409)
	post("siren", "off", true, 409)
	if len(cloud.actions) != 0 {
		t.Fatal("cloud fallback")
	}
}

func TestLakeSirenLifetime(t *testing.T) {
	for _, name := range []string{"pan4", "bulb"} {
		f := &fakeLake{run: func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }}
		srv, conn, _ := dialLakeShim(t, f, "/internal/wyze/lake/"+name, nil)
		if m := exchangeLakeOffer(t, conn); m.Type != "webrtc/answer" {
			t.Fatal(m.Type)
		}
		err := srv.LakeRemote().SetSiren(t.Context(), name, false)
		if (err == nil) != (name == "bulb") {
			t.Fatalf("%s live command: %v", name, err)
		}
		_ = conn.Close()
		waitFor(t, f.closed, "session still open")
		if err := srv.LakeRemote().SetSiren(t.Context(), name, false); err == nil {
			t.Fatalf("%s retained a closed session", name)
		}
	}
}
