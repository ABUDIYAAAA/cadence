package media

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"devclubxnst.com/cadence/internal/storage"
)

const multipartOverheadBytes = 1 << 20 // 1 MiB slack for multipart headers

var (
	ErrStorageNotConfigured = errors.New("media storage is not configured")
	ErrImageTooLarge        = errors.New("image exceeds maximum size of 10 MB")
	ErrInvalidImageType     = errors.New("image must be a JPEG, PNG, or WebP file")
	ErrMissingFormFile      = errors.New("missing image file field in multipart form")
)

// IsMultipartUpload reports whether r is a multipart/form-data upload request.
// Used by bootstrap's default 2 MiB body-size limiter so image upload handlers can enforce their own 10 MiB cap.
func IsMultipartUpload(r *http.Request) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type"))), "multipart/form-data")
}

// ReadMultipartImage enforces the 10 MiB upload cap, parses the multipart form, and returns raw bytes for fieldName.
func ReadMultipartImage(w http.ResponseWriter, r *http.Request, fieldName string) ([]byte, error) {
	r.Body = http.MaxBytesReader(w, r.Body, MaxUploadBytes+multipartOverheadBytes)
	if err := r.ParseMultipartForm(MaxUploadBytes); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			return nil, ErrImageTooLarge
		}
		return nil, fmt.Errorf("%w: expected '%s' file field", ErrMissingFormFile, fieldName)
	}

	file, _, err := r.FormFile(fieldName)
	if err != nil {
		return nil, fmt.Errorf("%w: missing '%s' file field", ErrMissingFormFile, fieldName)
	}
	defer file.Close()

	rawBytes, err := io.ReadAll(io.LimitReader(file, MaxUploadBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read uploaded file: %w", err)
	}
	if len(rawBytes) == 0 {
		return nil, ErrInvalidImageType
	}
	if len(rawBytes) > MaxUploadBytes {
		return nil, ErrImageTooLarge
	}
	return rawBytes, nil
}

// ValidateAndStageImage verifies size & MIME type (JPEG/PNG/WebP) and stages rawBytes in store at rawKey.
func ValidateAndStageImage(ctx context.Context, store storage.ObjectStore, rawKey string, rawBytes []byte) error {
	if store == nil {
		return ErrStorageNotConfigured
	}
	if len(rawBytes) == 0 {
		return ErrInvalidImageType
	}
	if len(rawBytes) > MaxUploadBytes {
		return ErrImageTooLarge
	}
	contentType := http.DetectContentType(rawBytes)
	switch contentType {
	case "image/jpeg", "image/png", "image/webp":
	default:
		return ErrInvalidImageType
	}
	if err := store.Put(ctx, rawKey, bytes.NewReader(rawBytes), int64(len(rawBytes)), contentType, ""); err != nil {
		return fmt.Errorf("stage raw image %q: %w", rawKey, err)
	}
	return nil
}
