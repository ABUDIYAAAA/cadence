package media

import (
	"io"
	"net/http"
	"path"
	"strings"

	"devclubxnst.com/cadence/internal/storage"
	"devclubxnst.com/cadence/pkg/utils"
	"github.com/go-chi/chi/v5"
)

// RegisterRoutes mounts the public read-only media proxy at GET /media/*
// so R2 buckets can remain completely private while immutable WebP assets are edge-cached.
func RegisterRoutes(r chi.Router, store storage.ObjectStore) {
	r.Get("/media/*", HandleServeMedia(store))
}

// HandleServeMedia streams allowlisted public WebP assets (fests/*.webp) from private R2 storage.
func HandleServeMedia(store storage.ObjectStore) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if store == nil {
			utils.ErrorJSON(w, http.StatusServiceUnavailable, "media storage not configured")
			return
		}

		rawKey := chi.URLParam(r, "*")
		key, ok := sanitizePublicMediaKey(rawKey)
		if !ok {
			utils.ErrorJSON(w, http.StatusNotFound, "media not found")
			return
		}

		obj, err := store.Get(r.Context(), key)
		if err != nil {
			utils.ErrorJSON(w, http.StatusNotFound, "media not found")
			return
		}
		defer func() { _ = obj.Close() }()

		w.Header().Set("Content-Type", "image/webp")
		w.Header().Set("Cache-Control", immutableCacheControl)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.WriteHeader(http.StatusOK)
		_, _ = io.Copy(w, obj)
	}
}

// sanitizePublicMediaKey strictly allows only finalized fest WebP assets under fests/
// and blocks path traversal, tmp/ staging files, and non-WebP objects.
func sanitizePublicMediaKey(raw string) (string, bool) {
	if raw == "" || strings.Contains(raw, "..") || strings.Contains(raw, "\\") {
		return "", false
	}
	cleaned := strings.TrimLeft(path.Clean("/"+raw), "/")
	if !strings.HasPrefix(cleaned, "fests/") || !strings.HasSuffix(cleaned, ".webp") {
		return "", false
	}
	return cleaned, true
}
