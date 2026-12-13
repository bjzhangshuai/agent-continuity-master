package httpapi

import (
	"github.com/agent-continuity/agent-continuity-master/internal/license"
	"net/http"
	"os"
	"time"
)

// Operator-only status and refresh. The signed lease and activation token
// never leave the server. Updating the mounted Secret needs no restart.
func (s *Server) deploymentLicense(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if s.bootstrapToken == "" || !secureEqual(r.Header.Get("X-Bootstrap-Token"), s.bootstrapToken) {
		writeError(w, 403, "forbidden", "operator credentials required")
		return
	}
	if r.Method == http.MethodPost {
		file := os.Getenv("CONTINUITY_LICENSE_CONFIG_FILE")
		if file == "" {
			writeError(w, 409, "license_unconfigured", "mount a deployment activation secret first")
			return
		}
		if err := license.Refresh(r.Context(), s.store, file); err != nil {
			writeError(w, 502, "license_refresh_failed", "could not verify deployment lease")
			return
		}
	}
	i, err := s.store.Installation(r.Context())
	if err != nil {
		writeStorageError(w, err)
		return
	}
	writeJSON(w, 200, i.Status(time.Now()))
}
