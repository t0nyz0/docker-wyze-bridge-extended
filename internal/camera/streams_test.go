package camera

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"github.com/IDisposable/docker-wyze-bridge/internal/config"
	"github.com/IDisposable/docker-wyze-bridge/internal/go2rtcmgr"
	"github.com/IDisposable/docker-wyze-bridge/internal/lanresolve"
	"github.com/IDisposable/docker-wyze-bridge/internal/wyzeapi"
)

func TestRegisterStream_LastChangeWins(t *testing.T) {
	// Audio and quality changes that overlap each re-register the
	// camera. The PUTs go out in order, so go2rtc ends with the URL for
	// the camera's final state.
	r := &scriptedResolver{result: lanresolve.Result{Verified: true, Source: "cloud"}, checkOK: true}
	mgr, _ := newLanIPTestManager(t, r)
	cam := streamingV3(t, mgr, "pet_cam", "192.168.4.140")
	rec, client := newStreamRecorder(t)
	mgr.SetGo2RTCAPI(client)

	var wg sync.WaitGroup
	for i := range 20 {
		wg.Add(2)
		go func() {
			defer wg.Done()
			_ = mgr.SetAudio(context.Background(), "pet_cam", i%2 == 0)
		}()
		go func() {
			defer wg.Done()
			q := "hd"
			if i%2 == 0 {
				q = "sd"
			}
			_, _ = mgr.SetQuality(context.Background(), "pet_cam", q)
		}()
	}
	wg.Wait()

	rec.mu.Lock()
	defer rec.mu.Unlock()
	if got, want := rec.put["pet_cam"], cam.StreamURL(); got != want {
		t.Errorf("go2rtc has %q, want %q", got, want)
	}
}

func TestRemoveStreams_StopsLaterRegisters(t *testing.T) {
	rec, client := newStreamRecorder(t)
	mgr, _ := newTestManager(t)
	cam := NewCamera(wyzeapi.CameraInfo{Name: "gone", Model: "HL_CAM4", MAC: "80482CAE6501", LanIP: "192.0.2.20"}, "hd", true, false)
	mgr.cameras["gone"] = cam

	mgr.removeStreams(context.Background(), client, cam)
	mgr.registerStream(context.Background(), client, cam)

	rec.mu.Lock()
	defer rec.mu.Unlock()
	if _, ok := rec.put["gone"]; ok {
		t.Error("registerStream put a removed camera back")
	}
}

func TestDiscover_NoGo2RTCCallUnderManagerLock(t *testing.T) {
	// go2rtc deletes for a renamed camera run after Discover drops
	// m.mu: a go2rtc call that waits on the manager must not hang.
	var mgr *Manager
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			done := make(chan struct{})
			go func() { mgr.Cameras(); close(done) }()
			select {
			case <-done:
			case <-time.After(2 * time.Second):
				t.Error("go2rtc DELETE ran with the manager lock held")
			}
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)

	wyzeSrv := mockWyzeAPIServer(t)
	cfg := &config.Config{Quality: "hd", Audio: true, CamOverrides: map[string]config.CamOverride{}, RefreshInterval: time.Hour}
	wapi := wyzeapi.NewClient(wyzeapi.Credentials{}, "test", zerolog.Nop())
	wapi.SetAuth(&wyzeapi.AuthState{AccessToken: "tok", RefreshToken: "r", ExpiresAt: time.Now().Add(24 * time.Hour)})
	wapi.WyzeURL = wyzeSrv.URL
	mgr = NewManager(cfg, wapi, go2rtcmgr.NewAPIClient(srv.URL, zerolog.Nop()), zerolog.Nop())
	mgr.cameras["yard"] = NewCamera(wyzeapi.CameraInfo{Name: "yard", Nickname: "Yard", MAC: "AABB02"}, "hd", true, false)

	if err := mgr.Discover(context.Background()); err != nil {
		t.Fatal(err)
	}
	if mgr.GetCamera("yard") != nil {
		t.Error("renamed camera still in the registry")
	}
}

func TestDeleteStreams_FailedDeleteKeepsFlag(t *testing.T) {
	// go2rtc answers the first DELETE with an error: the light stream
	// stays marked, so the next delete asks again.
	var (
		mu      sync.Mutex
		fail    = true
		deletes []string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		src := r.URL.Query().Get("src")
		deletes = append(deletes, src)
		if fail && src == "porch"+go2rtcmgr.LightSuffix {
			http.Error(w, "config write failed", http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)
	client := go2rtcmgr.NewAPIClient(srv.URL, zerolog.Nop())
	mgr, _ := newTestManager(t)
	cam := NewCamera(wyzeapi.CameraInfo{Name: "porch", Model: "HL_CFL2", MAC: "80482CAE6502"}, "hd", true, false)
	cam.streams.light.Store(true)

	mgr.stopStreams(context.Background(), client, cam)
	if !cam.streams.light.Load() {
		t.Fatal("light flag cleared after a failed delete")
	}

	mu.Lock()
	fail = false
	mu.Unlock()
	mgr.stopStreams(context.Background(), client, cam)
	if cam.streams.light.Load() {
		t.Error("light flag still set after the delete went through")
	}
	mu.Lock()
	defer mu.Unlock()
	n := 0
	for _, d := range deletes {
		if d == "porch"+go2rtcmgr.LightSuffix {
			n++
		}
	}
	if n != 2 {
		t.Errorf("light stream deleted %d times, want 2", n)
	}
}

func TestDeleteStreams_UnreachableCountsAsGone(t *testing.T) {
	// A go2rtc that refuses the connection has no streams left.
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	client := go2rtcmgr.NewAPIClient(url, zerolog.Nop())
	mgr, _ := newTestManager(t)
	cam := NewCamera(wyzeapi.CameraInfo{Name: "porch", Model: "HL_CFL2", MAC: "80482CAE6502"}, "hd", true, false)
	cam.streams.light.Store(true)

	mgr.stopStreams(context.Background(), client, cam)
	if cam.streams.light.Load() {
		t.Error("light flag still set with go2rtc down")
	}
}

func TestStopStream_StaysStoppedUntilStart(t *testing.T) {
	// A go2rtc restart, a discovery refresh or a quality change does not
	// put a stopped camera back; a start does.
	r := &scriptedResolver{result: lanresolve.Result{Verified: true, Source: "cloud"}, checkOK: true}
	mgr, _ := newLanIPTestManager(t, r)
	cam := streamingV3(t, mgr, "pet_cam", "192.168.4.140")
	rec, client := newStreamRecorder(t)
	mgr.SetGo2RTCAPI(client)
	ctx := context.Background()

	mgr.StopStream(ctx, "pet_cam")
	mgr.Reregister(ctx)
	mgr.ConnectAll(ctx)
	mgr.registerStream(ctx, client, cam)

	rec.mu.Lock()
	_, put := rec.put["pet_cam"]
	rec.mu.Unlock()
	if put {
		t.Error("a stopped camera was put back in go2rtc")
	}
	if got := cam.GetState(); got != StateOffline {
		t.Errorf("state = %v after stop, want offline", got)
	}

	mgr.StartStream(ctx, "pet_cam")
	rec.mu.Lock()
	_, put = rec.put["pet_cam"]
	rec.mu.Unlock()
	if !put {
		t.Error("start did not put the camera back in go2rtc")
	}
	if got := cam.GetState(); got != StateStreaming {
		t.Errorf("state = %v after start, want streaming", got)
	}
}

func TestLakeMediaRegistrationRetiresOldViewers(t *testing.T) {
	mgr, _ := newTestManager(t)
	mgr.cfg.BridgePort = 5080
	cam := newLakeCam("pan4")
	mgr.InjectCamera("pan4", cam)
	rec, client := newStreamRecorder(t)
	mgr.SetGo2RTCAPI(client)
	ctx := context.Background()

	version := func() string {
		t.Helper()
		rec.mu.Lock()
		src := rec.put["pan4"]
		rec.mu.Unlock()
		u, err := url.Parse(strings.TrimPrefix(src, "webrtc:"))
		if err != nil || u.Path != "/internal/wyze/lake/pan4" || u.Fragment != "format=lake" {
			t.Fatalf("registered source %q", src)
		}
		v := u.Query().Get("stream-version")
		if v == "" {
			t.Fatal("registered source is unversioned")
		}
		return v
	}
	lease := func(v string) (context.Context, func()) {
		t.Helper()
		ctx, release, ok := cam.LakeStreamContext(ctx, v)
		if !ok {
			t.Fatal("current stream refused")
		}
		t.Cleanup(release)
		return ctx, release
	}
	refuse := func(v string) {
		t.Helper()
		if _, release, ok := cam.LakeStreamContext(ctx, v); ok {
			release()
			t.Fatal("stopped or superseded stream accepted")
		}
	}
	cancelled := func(ctx context.Context) {
		t.Helper()
		select {
		case <-ctx.Done():
		case <-time.After(time.Second):
			t.Fatal("old viewer still active")
		}
	}

	mgr.StartStream(ctx, "pan4")
	first := version()
	viewer, releaseViewer := lease(first)
	manual, releaseManual := lease("")
	mgr.StopStream(ctx, "pan4")
	cancelled(viewer)
	cancelled(manual)
	releaseViewer()
	releaseManual()
	refuse(first)
	refuse("")

	mgr.StartStream(ctx, "pan4")
	second := version()
	if second == first {
		t.Fatal("registration version was reused")
	}
	refuse(first)
	viewer, releaseViewer = lease(second)

	mgr.RestartStream(ctx, "pan4")
	cancelled(viewer)
	releaseViewer()
	refuse(second)
	if replacement, _ := lease(version()); replacement.Err() != nil {
		t.Fatal("replacement viewer is already cancelled")
	}
}

func TestHealthCheckIgnoresSupersededObservation(t *testing.T) {
	for _, action := range []string{"new engine client", "same engine client reattached"} {
		t.Run(action, func(t *testing.T) {
			mgr, _ := newTestManager(t)
			cam := newLakeCam("pan4")
			mgr.InjectCamera("pan4", cam)
			entered, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
			var releaseOnce sync.Once
			unblock := func() { releaseOnce.Do(func() { close(release) }) }
			old := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet {
					close(entered)
					<-release
					_, _ = w.Write([]byte("{}"))
					return
				}
				w.WriteHeader(http.StatusOK)
			}))
			t.Cleanup(old.Close)
			t.Cleanup(unblock)
			ctx := context.Background()
			client := go2rtcmgr.NewAPIClient(old.URL, zerolog.Nop())
			mgr.SetGo2RTCAPI(client)
			mgr.StartStream(ctx, "pan4")
			go func() {
				defer close(done)
				mgr.HealthCheck(ctx)
			}()
			select {
			case <-entered:
			case <-time.After(time.Second):
				t.Fatal("health poll did not start")
			}

			switch action {
			case "new engine client":
				_, client := newStreamRecorder(t)
				mgr.SetGo2RTCAPI(client)
			case "same engine client reattached":
				mgr.SetGo2RTCAPI(client)
			}
			unblock()
			select {
			case <-done:
			case <-time.After(time.Second):
				t.Fatal("health poll did not return")
			}
			if cam.GetState() != StateStreaming || cam.GetErrorCount() != 0 {
				t.Fatalf("old poll changed status to %v, errors=%d", cam.GetState(), cam.GetErrorCount())
			}
		})
	}
}

func TestStaleHealthObservationAfterLakeReplacement(t *testing.T) {
	mgr, _ := newTestManager(t)
	cam := newLakeCam("pan4")
	mgr.InjectCamera("pan4", cam)
	_, client := newStreamRecorder(t)
	mgr.SetGo2RTCAPI(client)
	ctx := context.Background()
	mgr.StartStream(ctx, "pan4")
	old := mgr.streamRevision(cam).camera
	mgr.RestartStream(ctx, "pan4")

	mgr.observeCameraHealth(cam, old, nil, time.Now())
	if cam.GetState() != StateStreaming || cam.GetErrorCount() != 0 {
		t.Fatalf("old poll changed status to %v, errors=%d", cam.GetState(), cam.GetErrorCount())
	}
}

func TestLateAutomaticRestartCannotReplaceNewStream(t *testing.T) {
	mgr, _ := newTestManager(t)
	cam := newLakeCam("pan4")
	mgr.InjectCamera("pan4", cam)
	rec, client := newStreamRecorder(t)
	mgr.SetGo2RTCAPI(client)
	ctx := context.Background()
	mgr.StartStream(ctx, "pan4")
	old := mgr.streamRevision(cam)

	mgr.StopStream(ctx, "pan4")
	mgr.StartStream(ctx, "pan4")
	rec.mu.Lock()
	want := rec.put["pan4"]
	rec.mu.Unlock()
	if mgr.registerStreamAt(ctx, client, cam, &old) {
		t.Fatal("stale automatic restart succeeded")
	}
	rec.mu.Lock()
	got := rec.put["pan4"]
	rec.mu.Unlock()
	if got != want || cam.GetState() != StateStreaming {
		t.Fatalf("stale restart replaced %q with %q", want, got)
	}
}

func TestLakeHandoffWaitsForRetiredSessionAndRejectsStoppedAdmission(t *testing.T) {
	cam := newLakeCam("pan4")
	cam.streams.lakeVersion = "1"
	oldCtx, releaseOld, ok := cam.LakeStreamContext(t.Context(), "1")
	if !ok {
		t.Fatal("initial registration refused")
	}
	defer releaseOld()

	mgr, _ := newTestManager(t)
	replace := func(version string) {
		cam.streams.mu.Lock()
		defer cam.streams.mu.Unlock()
		cam.streams.retireLake()
		cam.streams.lakeVersion = version
	}
	replace("2")
	select {
	case <-oldCtx.Done():
	case <-time.After(time.Second):
		t.Fatal("retired viewer was not cancelled")
	}
	waitCtx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
	defer cancel()
	if _, release, ok := cam.LakeStreamContext(waitCtx, "2"); ok {
		release()
		t.Fatal("replacement entered before the old session released")
	}

	waiting := make(chan bool, 1)
	go func() {
		_, release, ok := cam.LakeStreamContext(t.Context(), "2")
		if ok {
			release()
		}
		waiting <- ok
	}()
	mgr.stopStreams(t.Context(), nil, cam)
	select {
	case ok := <-waiting:
		if ok {
			t.Fatal("stopped registration admitted a waiting replacement")
		}
	case <-time.After(time.Second):
		t.Fatal("Stop did not cancel the waiting replacement")
	}

	mgr.startStreams(cam)
	replace("3")
	releaseOld()
	if _, release, ok := cam.LakeStreamContext(t.Context(), "3"); ok {
		release()
	} else {
		t.Fatal("current registration remained blocked after the old session released")
	}
}

func TestLakeRetryClaimRunsOnlyAfterFinalRegistrationGuard(t *testing.T) {
	mgr, _ := newTestManager(t)
	cam := newLakeCam("pan4")
	mgr.InjectCamera("pan4", cam)
	_, client := newStreamRecorder(t)
	mgr.SetGo2RTCAPI(client)
	mgr.StartStream(t.Context(), "pan4")
	stale := mgr.streamRevision(cam)
	mgr.StopStream(t.Context(), "pan4")
	mgr.StartStream(t.Context(), "pan4")

	claims := 0
	claim := func() bool {
		claims++
		return true
	}
	if attempted, _ := mgr.registerStreamWhen(t.Context(), client, cam, &stale, claim); attempted || claims != 0 {
		t.Fatal("stale registration charged a retry")
	}
	current := mgr.streamRevision(cam)
	if attempted, registered := mgr.registerStreamWhen(t.Context(), client, cam, &current, claim); !attempted || !registered || claims != 1 {
		t.Fatal("current registration did not charge precisely one attempt")
	}
}
