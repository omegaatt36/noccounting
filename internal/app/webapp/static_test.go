package webapp

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/omegaatt36/noccounting/internal/app/webapp/components/utils"
)

func TestVersionedStaticAssets(t *testing.T) {
	mux := http.NewServeMux()
	(&Handler{}).RegisterRoutes(mux)

	get := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		return w
	}

	// htmx.min.js is checked in, so it is there before anything is generated.
	current := get("/static/build/" + utils.ScriptVersion + "/htmx.min.js")
	if current.Code != http.StatusOK || current.Header().Get("Cache-Control") != "" {
		t.Errorf("this version: code %d, Cache-Control %q", current.Code, current.Header().Get("Cache-Control"))
	}

	other := get("/static/build/1/htmx.min.js")
	if other.Code != http.StatusOK || other.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("another version: code %d, Cache-Control %q", other.Code, other.Header().Get("Cache-Control"))
	}

	if plain := get("/static/htmx.min.js"); plain.Code != http.StatusOK {
		t.Errorf("unversioned: code %d", plain.Code)
	}

	if missing := get("/static/build/1/nothing.js"); missing.Code != http.StatusNotFound {
		t.Errorf("missing file: code %d", missing.Code)
	}
}
