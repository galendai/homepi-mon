package webadmin

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/galendai/homepi-mon/internal/displayconfig"
	"github.com/galendai/homepi-mon/internal/displaydeploy"
)

type homeImageManager interface {
	HomeImageTarget(context.Context) (deviceID, revision string, err error)
	SetHomeImage(ctx context.Context, revision string, pixels []byte) error
}

func (s *Server) handleHomeImage(w http.ResponseWriter, r *http.Request) {
	manager, ok := s.cfg.DisplayManager.(homeImageManager)
	if !ok {
		writeJSONError(w, http.StatusServiceUnavailable, errors.New("Display image management is unavailable."))
		return
	}

	var pixels []byte // nil restores the built-in scene
	status := "restored"
	switch r.Method {
	case http.MethodGet:
		device, revision, err := manager.HomeImageTarget(r.Context())
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, errors.New("Unable to read the saved Display target."))
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"device_id": device, "revision": revision})
		return
	case http.MethodPut:
		if r.Header.Get("Content-Type") != "application/octet-stream" {
			writeJSONError(w, http.StatusUnsupportedMediaType, errors.New("Send the preview as RGB565 pixels."))
			return
		}
		var err error
		pixels, err = io.ReadAll(io.LimitReader(r.Body, displayconfig.HomeImageSize+1))
		if err != nil || len(pixels) != displayconfig.HomeImageSize {
			writeJSONError(w, http.StatusBadRequest, errors.New("The HOME image must contain exactly 64 × 64 RGB565 pixels."))
			return
		}
		status = "applied"
	case http.MethodDelete:
		if r.ContentLength != 0 {
			writeJSONError(w, http.StatusBadRequest, errors.New("Restoring the built-in image requires an empty request."))
			return
		}
	default:
		w.Header().Set("Allow", "GET, PUT, DELETE")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	revision := r.Header.Get("If-Match")
	if unquoted, err := strconv.Unquote(revision); err == nil {
		revision = unquoted
	}
	if revision == "" {
		writeJSONError(w, http.StatusPreconditionRequired, errors.New("Refresh the Display target before changing its image."))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	switch err := manager.SetHomeImage(ctx, revision, pixels); {
	case err == nil:
		writeJSON(w, http.StatusOK, map[string]string{"status": status})
	case errors.Is(err, displaydeploy.ErrHomeImageTargetChanged):
		writeJSONError(w, http.StatusConflict, errors.New("The saved Display target changed. Review the target and try again."))
	case errors.Is(err, displaydeploy.ErrHomeImageUnsupported):
		writeJSONError(w, http.StatusUnprocessableEntity, errors.New("The running Display does not support HOME images. Update to a compatible GUI build."))
	default:
		writeJSONError(w, http.StatusBadGateway, errors.New("Could not confirm the image change on the Pi. Check the saved SSH connection and Display service, then retry."))
	}
}
