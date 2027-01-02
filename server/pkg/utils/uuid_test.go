package utils

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
)

func TestRequireUUIDParams_AndParseUUIDParam(t *testing.T) {
	r := chi.NewRouter()
	r.Route("/items/{itemId}", func(r chi.Router) {
		r.Use(RequireUUIDParams("itemId"))
		r.Get("/", func(w http.ResponseWriter, req *http.Request) {
			if _, ok := ParseUUIDParam(req, "itemId"); !ok {
				t.Fatal("expected ParseUUIDParam to succeed")
			}
			w.WriteHeader(http.StatusOK)
		})
		r.With(RequireUUIDParams("subId")).Get("/sub/{subId}", func(w http.ResponseWriter, req *http.Request) {
			w.WriteHeader(http.StatusOK)
		})
	})

	const validID = "11111111-1111-4111-8111-111111111111"

	cases := []struct {
		path string
		want int
	}{
		{"/items/" + validID, http.StatusOK},
		{"/items/not-a-uuid", http.StatusBadRequest},
		{"/items/" + validID + "/sub/" + validID, http.StatusOK},
		{"/items/" + validID + "/sub/bad", http.StatusBadRequest},
	}

	for _, tc := range cases {
		rr := httptest.NewRecorder()
		r.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, tc.path, nil))
		if rr.Code != tc.want {
			t.Fatalf("%s: got %d, want %d (body: %s)", tc.path, rr.Code, tc.want, rr.Body.String())
		}
	}
}
