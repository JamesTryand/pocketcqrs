//go:build smoke

package smoke

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// A person signed in at the deployment's own server, passed on by a frontend,
// sends a command here with nothing but that sign-in: the flags reach the check,
// the role they name opens what the model says it opens, and the event names
// the person.
func TestAFrontendPassesOnASignIn(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	var issuer string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/openid-configuration") {
			_ = json.NewEncoder(w).Encode(map[string]string{"issuer": issuer, "jwks_uri": issuer + "keys"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []any{map[string]string{"kid": "one", "kty": "RSA",
			"n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
			"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes())}}})
	}))
	defer server.Close()
	issuer = server.URL + "/"
	token := func(audience string) string {
		tok := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{"iss": issuer, "sub": "somebody",
			"aud": audience, "exp": time.Now().Add(5 * time.Minute).Unix()})
		tok.Header["kid"] = "one"
		out, err := tok.SignedString(key)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}

	h := startBackendFlags(t, map[string]string{"ticket.js": permTicket,
		"who.js": "//@trigger http\nfunction handle(request) { return {subject: request.auth.subject}; }\n"},
		"--cqrsSignInIssuer="+issuer, "--cqrsSignInAudience=the-app", "--cqrsSignInRole=operator",
		"--cqrsSubjectField=subject")
	send := func(id, token string) (int, string) {
		resp := h.do(http.MethodPost, h.BackendURL+"/api/cqrs/ticket/"+id+"/OpenTicket", jsonBody(map[string]any{}),
			map[string]string{"Authorization": "Bearer " + token})
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(raw)
	}
	status, body := send("s1", token("the-app"))
	if status != http.StatusOK {
		t.Fatalf("the person's own command: %d %s", status, body)
	}
	if !strings.Contains(body, `"actor":"somebody"`) {
		t.Errorf("the event does not name the person as the server does: %s", body)
	}
	resp := h.do(http.MethodGet, h.BackendURL+"/api/fn/who", nil, map[string]string{"Authorization": "Bearer " + token("the-app")})
	defer resp.Body.Close()
	if raw, _ := io.ReadAll(resp.Body); !strings.Contains(string(raw), `"subject":"somebody"`) {
		t.Errorf("an http function is told another caller: %d %s", resp.StatusCode, raw)
	}
	// a subject of only spaces would be nobody to a command and somebody to a read rule
	var users struct {
		Fields []map[string]any `json:"fields"`
	}
	h.apiOK(http.MethodGet, "/api/collections/users", nil, &users)
	h.apiOK(http.MethodPatch, "/api/collections/users", jsonBody(map[string]any{
		"fields": append(users.Fields, map[string]any{"name": "subject", "type": "text"})}), nil)
	for subject, want := range map[string]int{"  ": http.StatusBadRequest, "ann-1": http.StatusOK} {
		status, body := h.api(http.MethodPost, "/api/collections/users/records", jsonBody(map[string]any{"subject": subject,
			"email": "a" + strings.TrimSpace(subject) + "@example.com", "password": "perm-pass-1234", "passwordConfirm": "perm-pass-1234"}), nil)
		if status != want {
			t.Errorf("storing the subject %q: %d %s", subject, status, body)
		}
	}
	if status, body := send("s2", token("another-app")); status != http.StatusUnauthorized {
		t.Errorf("another application's token: %d %s", status, body)
	}
	if status, body := send("s3", h.Token); status != http.StatusOK {
		t.Errorf("this program's own token: %d %s", status, body)
	}
}
