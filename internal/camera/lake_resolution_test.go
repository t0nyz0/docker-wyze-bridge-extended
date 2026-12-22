package camera

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/rs/zerolog"

	"github.com/IDisposable/docker-wyze-bridge/internal/go2rtcmgr"
)

func TestLakeResolutionRetryRequiresCurrentWatchedRegistration(t *testing.T) {
	mgr, _ := newTestManager(t)
	cam := newLakeCam("pan4")
	mgr.InjectCamera("pan4", cam)
	var puts atomic.Int32
	var viewer atomic.Bool
	var producer atomic.Uint32
	viewer.Store(true)
	producer.Store(9)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			consumers := "[]"
			if viewer.Load() {
				consumers = "[{}]"
			}
			fmt.Fprintf(w, lakeStreamFixture, producer.Load(), consumers)
		case http.MethodPut:
			puts.Add(1)
		}
	}))
	defer server.Close()
	mgr.SetGo2RTCAPI(go2rtcmgr.NewAPIClient(server.URL, zerolog.Nop()))
	ctx := context.Background()
	mgr.StartStream(ctx, "pan4")

	initial := mgr.ObserveLakeResolution(cam)
	viewer.Store(false)
	if attempt, _ := mgr.RetryLakeResolution(ctx, initial, 9); attempt {
		t.Fatal("attempted to reconnect after the viewer left")
	}
	viewer.Store(true)
	producer.Store(10)
	if attempt, _ := mgr.RetryLakeResolution(ctx, initial, 9); attempt {
		t.Fatal("attempted to reconnect a replacement producer")
	}

	mgr.StopStream(ctx, "pan4")
	if attempt, _ := mgr.RetryLakeResolution(ctx, initial, 10); attempt {
		t.Fatal("attempted to reconnect a stopped camera")
	}
	mgr.StartStream(ctx, "pan4")
	if attempt, _ := mgr.RetryLakeResolution(ctx, initial, 10); attempt {
		t.Fatal("attempted to reconnect from an earlier registration")
	}
	checked := mgr.ObserveLakeResolution(cam)
	mgr.SetGo2RTCAPI(mgr.go2rtcClient())
	if attempt, _ := mgr.RetryLakeResolution(ctx, checked, 10); attempt {
		t.Fatal("attempted to reconnect from an earlier engine generation")
	}
	checked = mgr.ObserveLakeResolution(cam)
	if attempt, success := mgr.RetryLakeResolution(ctx, checked, 10); !attempt || !success {
		t.Fatal("current watched producer did not reconnect")
	}
	if puts.Load() != 3 {
		t.Fatalf("PUT count = %d, want two starts and one guarded retry", puts.Load())
	}
}

const lakeStreamFixture = `{"producers":[{"id":%d,"format_name":"webrtc/lake","receivers":[{"codec":{"codec_type":"video"}}]}],"consumers":%s}`
