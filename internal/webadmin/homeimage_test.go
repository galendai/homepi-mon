package webadmin_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/galendai/homepi-mon/internal/displayconfig"
	"github.com/galendai/homepi-mon/internal/displaydeploy"
	"github.com/galendai/homepi-mon/internal/webadmin"
)

type imageManager struct {
	offlineDisplayManager
	received chan []byte
}

func (*imageManager) HomeImageTarget(context.Context) (string, string, error) {
	return "pi-kiosk", "saved", nil
}

func (m *imageManager) SetHomeImage(_ context.Context, revision string, pixels []byte) error {
	switch revision {
	case "old":
		return displaydeploy.ErrHomeImageUnsupported
	case "offline":
		return errors.New("private SSH diagnostic")
	case "saved":
		m.received <- pixels
		return nil
	default:
		return displaydeploy.ErrHomeImageTargetChanged
	}
}

func TestHomeImageRequests(t *testing.T) {
	manager := &imageManager{received: make(chan []byte, 1)}
	server, url := newTestServerWithConfig(t, func(c *webadmin.Config) { c.DisplayManager = manager })
	origin := strings.TrimSuffix(url, "/")
	endpoint := url + "api/display/home-image"
	resp, body := doJSON(t, "GET", endpoint, "", "", nil)
	if resp.StatusCode != http.StatusOK || !bytes.Contains(body, []byte(`"device_id":"pi-kiosk"`)) || !bytes.Contains(body, []byte(`"revision":"saved"`)) {
		t.Fatalf("target: %d %s", resp.StatusCode, body)
	}

	pixels := bytes.Repeat([]byte{0x34, 0x12}, displayconfig.HomeImageSize/2)
	for _, tt := range []struct {
		name, method, media, tag, csrf string
		body                           []byte
		want                           int
	}{
		{"upload", "PUT", "application/octet-stream", `"saved"`, server.CSRFToken(), pixels, 200},
		{"restore", "DELETE", "", `"saved"`, server.CSRFToken(), nil, 200},
		{"missing CSRF", "PUT", "application/octet-stream", `"saved"`, "", pixels, 403},
		{"short", "PUT", "application/octet-stream", `"saved"`, server.CSRFToken(), pixels[1:], 400},
		{"too large", "PUT", "application/octet-stream", `"saved"`, server.CSRFToken(), append(bytes.Clone(pixels), 0), 400},
		{"raw PNG", "PUT", "image/png", `"saved"`, server.CSRFToken(), pixels, 415},
		{"delete body", "DELETE", "", `"saved"`, server.CSRFToken(), []byte("x"), 400},
		{"target required", "DELETE", "", "", server.CSRFToken(), nil, 428},
		{"target changed", "DELETE", "", `"different"`, server.CSRFToken(), nil, 409},
		{"older binary", "PUT", "application/octet-stream", `"old"`, server.CSRFToken(), pixels, 422},
		{"SSH unavailable", "DELETE", "", `"offline"`, server.CSRFToken(), nil, 502},
	} {
		t.Run(tt.name, func(t *testing.T) {
			req, err := http.NewRequest(tt.method, endpoint, bytes.NewReader(tt.body))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Origin", origin)
			req.Header.Set("X-CSRF-Token", tt.csrf)
			req.Header.Set("If-Match", tt.tag)
			req.Header.Set("Content-Type", tt.media)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			if err != nil || resp.StatusCode != tt.want || bytes.Contains(body, []byte("private SSH diagnostic")) {
				t.Fatalf("got %d %s, %v", resp.StatusCode, body, err)
			}
			select {
			case got := <-manager.received:
				if tt.want != http.StatusOK || !bytes.Equal(got, tt.body) || (got == nil) != (tt.method == "DELETE") {
					t.Fatal("unexpected image mutation")
				}
			default:
				if tt.want == http.StatusOK {
					t.Fatal("missing mutation")
				}
			}
		})
	}
}
