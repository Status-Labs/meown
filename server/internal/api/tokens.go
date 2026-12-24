package api

import (
	"errors"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	"meown/server/internal/store"
)

const apiTokenPrefix = "mwk_"

// CreateTokenRequest names a new API token. scopes: ["read"] or ["read", "write"] (the default).
type CreateTokenRequest struct {
	Name   string   `json:"name"`
	Scopes []string `json:"scopes,omitempty"`
}

type newTokenResponse struct {
	store.APIToken
	// Token is the secret. Send it as "Authorization: Bearer <token>". It is not shown again.
	Token string `json:"token"`
}

// allowed: read covers GET; write covers everything else.
func allowed(scopes []string, method string) bool {
	if method == http.MethodGet || method == http.MethodHead {
		return slices.Contains(scopes, "read") || slices.Contains(scopes, "write")
	}
	return slices.Contains(scopes, "write")
}

// sessionOnly keeps API tokens from minting or revoking tokens, so a leaked token can't entrench itself.
func (a *API) sessionOnly(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if isToken(r) {
			writeError(w, http.StatusForbidden, "session_required", "sign in with a password to manage API tokens")
			return
		}
		next(w, r)
	}
}

func (a *API) listTokens(w http.ResponseWriter, r *http.Request) {
	ts, err := a.store.Tokens(r.Context(), currentUser(r).ID)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, tokenList{Tokens: ts})
}

func (a *API) createToken(w http.ResponseWriter, r *http.Request) {
	var req CreateTokenRequest
	if !readJSON(w, r, &req) {
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || utf8.RuneCountInString(req.Name) > 64 {
		writeError(w, http.StatusBadRequest, "invalid_name", "name must be 1-64 characters")
		return
	}
	if len(req.Scopes) == 0 {
		req.Scopes = []string{"read", "write"}
	}
	for _, sc := range req.Scopes {
		if sc != "read" && sc != "write" {
			writeError(w, http.StatusBadRequest, "invalid_scope", `scopes are "read" and "write"`)
			return
		}
	}
	slices.Sort(req.Scopes)
	req.Scopes = slices.Compact(req.Scopes)
	secret := apiTokenPrefix + strings.TrimPrefix(newToken(), "mw_")
	t, err := a.store.CreateToken(r.Context(), currentUser(r).ID, req.Name, secret, req.Scopes)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, newTokenResponse{APIToken: t, Token: secret})
}

func (a *API) revokeToken(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	err := a.store.RevokeToken(r.Context(), currentUser(r).ID, id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "token_not_found", "no such token")
		return
	}
	if err != nil {
		a.internal(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
