package logger

import (
	"bufio"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

type fullResponseWriter struct {
	*httptest.ResponseRecorder
	hijacked      bool
	flushed       bool
	readDeadline  time.Time
	writeDeadline time.Time
}

func (f *fullResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	f.hijacked = true
	return nil, nil, nil
}

func (f *fullResponseWriter) Flush() {
	f.flushed = true
}

func (f *fullResponseWriter) SetReadDeadline(t time.Time) error {
	f.readDeadline = t
	return nil
}

func (f *fullResponseWriter) SetWriteDeadline(t time.Time) error {
	f.writeDeadline = t
	return nil
}

func TestHTTPMiddleware_PreservesHijackerFlusherAndResponseController(t *testing.T) {
	discardLogger := slog.New(slog.NewTextHandler(io.Discard, nil))
	deadline := time.Now().Add(2 * time.Minute).Truncate(time.Second)

	var (
		hijackErr        error
		readDeadlineErr  error
		writeDeadlineErr error
		flushErr         error
	)

	handler := HTTPMiddleware(discardLogger)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h, ok := w.(http.Hijacker)
		if !ok {
			t.Fatal("expected wrapped ResponseWriter to implement http.Hijacker")
		}
		_, _, hijackErr = h.Hijack()

		fl, ok := w.(http.Flusher)
		if !ok {
			t.Fatal("expected wrapped ResponseWriter to implement http.Flusher")
		}
		fl.Flush()

		rc := http.NewResponseController(w)
		readDeadlineErr = rc.SetReadDeadline(deadline)
		writeDeadlineErr = rc.SetWriteDeadline(deadline)
		flushErr = rc.Flush()
	}))

	rec := &fullResponseWriter{ResponseRecorder: httptest.NewRecorder()}
	req := httptest.NewRequest(http.MethodGet, "/api/v3/ws", nil)
	handler.ServeHTTP(rec, req)

	if hijackErr != nil {
		t.Fatalf("Hijack returned error: %v", hijackErr)
	}
	if !rec.hijacked {
		t.Fatal("expected Hijack to delegate to underlying ResponseWriter")
	}
	if !rec.flushed {
		t.Fatal("expected Flush to delegate to underlying ResponseWriter")
	}
	if readDeadlineErr != nil {
		t.Fatalf("SetReadDeadline returned error: %v", readDeadlineErr)
	}
	if !rec.readDeadline.Equal(deadline) {
		t.Fatalf("expected read deadline %v, got %v", deadline, rec.readDeadline)
	}
	if writeDeadlineErr != nil {
		t.Fatalf("SetWriteDeadline returned error: %v", writeDeadlineErr)
	}
	if !rec.writeDeadline.Equal(deadline) {
		t.Fatalf("expected write deadline %v, got %v", deadline, rec.writeDeadline)
	}
	if flushErr != nil {
		t.Fatalf("ResponseController.Flush returned error: %v", flushErr)
	}
}

type plainResponseWriter struct {
	header http.Header
}

func (p *plainResponseWriter) Header() http.Header         { return p.header }
func (p *plainResponseWriter) Write(b []byte) (int, error) { return len(b), nil }
func (p *plainResponseWriter) WriteHeader(int)             {}

func TestResponseWriterWrapper_HijackUnsupported(t *testing.T) {
	rw := &responseWriterWrapper{
		ResponseWriter: &plainResponseWriter{header: make(http.Header)},
		statusCode:     http.StatusOK,
	}

	_, _, err := rw.Hijack()
	if !errors.Is(err, http.ErrNotSupported) {
		t.Fatalf("expected http.ErrNotSupported, got %v", err)
	}
}

func TestResponseWriterWrapper_Unwrap(t *testing.T) {
	underlying := httptest.NewRecorder()
	rw := &responseWriterWrapper{ResponseWriter: underlying, statusCode: http.StatusOK}
	if got := rw.Unwrap(); got != underlying {
		t.Fatalf("expected Unwrap to return underlying writer, got %v", got)
	}
}
