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

// publicMediaTypes maps strictly allowlisted file extensions under fests/ to safe Content-Types.
// Executable and active web types (.html, .svg, .js, etc.) are intentionally excluded.
var publicMediaTypes = map[string]struct {
	contentType string
	inline      bool
}{
	".webp": {contentType: "image/webp", inline: true},
	".png":  {contentType: "image/png", inline: true},
	".jpg":  {contentType: "image/jpeg", inline: true},
	".jpeg": {contentType: "image/jpeg", inline: true},
	".pdf":  {contentType: "application/pdf", inline: true},
	".doc":  {contentType: "application/msword", inline: false},
	".docx": {contentType: "application/vnd.openxmlformats-officedocument.wordprocessingml.document", inline: false},
	".xls":  {contentType: "application/vnd.ms-excel", inline: false},
	".xlsx": {contentType: "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", inline: false},
	".ppt":  {contentType: "application/vnd.ms-powerpoint", inline: false},
	".pptx": {contentType: "application/vnd.openxmlformats-officedocument.presentationml.presentation", inline: false},
	".csv":  {contentType: "text/csv; charset=utf-8", inline: false},
	".txt":  {contentType: "text/plain; charset=utf-8", inline: false},
	".md":   {contentType: "text/markdown; charset=utf-8", inline: false},
}

// RegisterRoutes mounts the public read-only media proxy at GET /media/*
// so R2 buckets can remain completely private while immutable assets are edge-cached.
func RegisterRoutes(r chi.Router, store storage.ObjectStore) {
	r.Get("/media/*", HandleServeMedia(store))
}

// HandleServeMedia streams allowlisted public fest assets (WebP images and event file uploads) from private R2 storage.
func HandleServeMedia(store storage.ObjectStore) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if store == nil {
			utils.ErrorJSON(w, http.StatusServiceUnavailable, "media storage not configured")
			return
		}

		rawKey := chi.URLParam(r, "*")
		key, contentType, inline, ok := sanitizePublicMediaKey(rawKey)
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

		w.Header().Set("Content-Type", contentType)
		if !inline {
			w.Header().Set("Content-Disposition", "attachment")
		} else if contentType == "application/pdf" {
			// Sandbox inline PDFs so embedded scripting cannot execute on the API origin.
			w.Header().Set("Content-Security-Policy", "sandbox")
		}
		w.Header().Set("Cache-Control", immutableCacheControl)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.WriteHeader(http.StatusOK)
		_, _ = io.Copy(w, obj)
	}
}

// sanitizePublicMediaKey strictly allows only finalized fest assets under fests/ with an allowlisted extension
// and blocks path traversal, tmp/ staging files, and active/executable web types.
func sanitizePublicMediaKey(raw string) (string, string, bool, bool) {
	if raw == "" || strings.Contains(raw, "..") || strings.Contains(raw, "\\") {
		return "", "", false, false
	}
	cleaned := strings.TrimLeft(path.Clean("/"+raw), "/")
	if !strings.HasPrefix(cleaned, "fests/") {
		return "", "", false, false
	}
	// Event document uploads (/files/) may belong to draft or allowlist-restricted events
	// and must never be served unauthenticated with public immutable caching.
	if strings.Contains(cleaned, "/files/") {
		return "", "", false, false
	}
	ext := strings.ToLower(path.Ext(cleaned))
	spec, ok := publicMediaTypes[ext]
	if !ok {
		return "", "", false, false
	}
	return cleaned, spec.contentType, spec.inline, true
}
