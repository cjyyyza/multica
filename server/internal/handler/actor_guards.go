package handler

import (
	"net/http"

	"github.com/multica-ai/multica/server/internal/middleware"
)

// RequireHumanActor rejects machine credentials on human-only route groups.
// Auth strips client-supplied X-Actor-Source and stamps task_token, cloud_pat,
// or service_token; that authoritative header distinguishes a machine or
// service credential from a human session. resolveActor classifies workspace
// authorship and is not this authorization gate.
//
// Attach this middleware only to human-only scopes such as billing, credential
// management, approval/acceptance gates, and external identity binding
// preview/redeem. Issue and chat routes permit authorized agent traffic.
// Classify new auth sources here when adding them; unknown values currently
// remain human-equivalent.
func RequireHumanActor(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isMachineCredentialActor(r) {
			writeError(w, http.StatusForbidden, "this endpoint is only available to human actors")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// RequireHumanOrServiceActor allows human actors and workspace service tokens
// acting on behalf of a resolved member, while continuing to block daemon task
// tokens and cloud PATs.
func RequireHumanOrServiceActor(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		source := r.Header.Get("X-Actor-Source")
		if source == middleware.ActorSourceServiceToken {
			if r.Header.Get("X-User-ID") == "" {
				writeError(w, http.StatusForbidden, "a bound workspace member identity is required")
				return
			}
			next.ServeHTTP(w, r)
			return
		}
		if isMachineCredentialActor(r) {
			writeError(w, http.StatusForbidden, "this endpoint is only available to human actors")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// isMachineCredentialActor centralizes the authoritative actor-source check so
// sensitive handlers can keep a fail-closed backstop in addition to their
// router middleware. Unknown actor sources intentionally remain human-equivalent
// until their authentication branch is explicitly classified here.
func isMachineCredentialActor(r *http.Request) bool {
	switch r.Header.Get("X-Actor-Source") {
	case "task_token", "cloud_pat", middleware.ActorSourceServiceToken:
		return true
	default:
		return false
	}
}
