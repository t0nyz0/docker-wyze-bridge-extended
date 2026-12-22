package go2rtcmgr

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

const maxKeyframeSize = 16 << 20

// GetVideoKeyframe retrieves one native video keyframe in an MP4 fragment.
// Callers that only want already-live streams must check for viewers first.
func (c *APIClient) GetVideoKeyframe(ctx context.Context, name string, wait time.Duration) ([]byte, error) {
	query := url.Values{"src": {name}, "timeout": {wait.String()}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/api/frame.mp4?"+query.Encode(), nil)
	if err != nil {
		return nil, err
	}
	c.applyAuth(req)
	resp, err := c.slowClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("read video keyframe: HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxKeyframeSize+1))
	if err != nil {
		return nil, err
	}
	if len(data) == 0 || len(data) > maxKeyframeSize {
		return nil, fmt.Errorf("unexpected video keyframe size: %d bytes", len(data))
	}
	return data, nil
}
