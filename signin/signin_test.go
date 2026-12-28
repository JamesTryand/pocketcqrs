package signin

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/pocketbase/pocketbase/apis"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tests"
	"github.com/pocketbase/pocketbase/tools/types"

	"github.com/jamestryand/pocketcqrs/authverify"
)

// server is a sign-in server: its description, its keys, and tokens signed with
// them. It issues genuine tokens for other applications too.
type server struct {
	*httptest.Server
	issuer string
	rsa    *rsa.PrivateKey
	ec     *ecdsa.PrivateKey
	keys   atomic.Value // []map[string]any
	keysAt atomic.Value // where the description says they are; its own place when unset
	hang   atomic.Pointer[chan struct{}]
	asked  atomic.Int32 // times the keys were read
	down   atomic.Bool
}

func b64(n *big.Int) string { return base64.RawURLEncoding.EncodeToString(n.Bytes()) }

func rsaJWK(kid string, k *rsa.PrivateKey) map[string]any {
	return map[string]any{"kid": kid, "kty": "RSA", "use": "sig", "alg": "RS256", "n": b64(k.N), "e": b64(big.NewInt(int64(k.E)))}
}

func newServer(t *testing.T) *server {
	t.Helper()
	s := &server{}
	var err error
	if s.rsa, err = rsa.GenerateKey(rand.Reader, 2048); err != nil {
		t.Fatal(err)
	}
	if s.ec, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader); err != nil {
		t.Fatal(err)
	}
	s.keys.Store([]map[string]any{rsaJWK("one", s.rsa),
		{"kid": "curve", "kty": "EC", "crv": "P-256", "x": b64(s.ec.X), "y": b64(s.ec.Y)},
		{"kid": "later", "kty": "something new"}})
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.down.Load() {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		if c := s.hang.Load(); c != nil {
			<-*c
		}
		switch r.URL.Path {
		case "/app/.well-known/openid-configuration":
			at, ok := s.keysAt.Load().(string)
			if !ok {
				at = s.URL + "/app/jwks/"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"issuer": s.issuer, "jwks_uri": at})
		case "/moved":
			http.Redirect(w, r, "/app/jwks/", http.StatusFound)
		case "/app/jwks/":
			s.asked.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{"keys": s.keys.Load()})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(s.Close)
	s.issuer = s.URL + "/app/"
	return s
}

func (s *server) claims() jwt.MapClaims {
	now := time.Now()
	return jwt.MapClaims{"iss": s.issuer, "sub": "somebody", "aud": "the-app",
		"iat": now.Unix(), "exp": now.Add(5 * time.Minute).Unix()}
}

func sign(t *testing.T, m jwt.SigningMethod, kid string, key any, c jwt.MapClaims) string {
	t.Helper()
	tok := jwt.NewWithClaims(m, c)
	if kid != "" {
		tok.Header["kid"] = kid
	}
	out, err := tok.SignedString(key)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func (s *server) token(t *testing.T, change func(jwt.MapClaims)) string {
	c := s.claims()
	if change != nil {
		change(c)
	}
	return sign(t, jwt.SigningMethodRS256, "one", s.rsa, c)
}

func (s *server) verifier(t *testing.T) *Verifier {
	t.Helper()
	v, err := New(Config{Issuer: s.issuer, Audiences: []string{"another-app", "the-app"}, Role: "member"})
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestATokenOfTheServerSaysWhoIsCalling(t *testing.T) {
	s := newServer(t)
	v := s.verifier(t)
	want := CallerID(s.issuer, "somebody")
	for name, token := range map[string]string{
		"RSA":           s.token(t, nil),
		"a curve":       sign(t, jwt.SigningMethodES256, "curve", s.ec, s.claims()),
		"two audiences": s.token(t, func(c jwt.MapClaims) { c["aud"] = []string{"x", "the-app"} }),
	} {
		id, until, err := v.Verify(context.Background(), token)
		if err != nil || id != want {
			t.Errorf("%s: %q %v, want %q", name, id, err, want)
		}
		if d := time.Until(until); d < 4*time.Minute || d > 6*time.Minute {
			t.Errorf("%s: it runs out in %s", name, d)
		}
	}
	if n := s.asked.Load(); n != 1 {
		t.Errorf("the keys were read %d times, want once", n)
	}
}

func TestTokensThatAreRefused(t *testing.T) {
	s := newServer(t)
	other, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKIXPublicKey(&s.rsa.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	public := pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})
	with := func(k string, val any) string {
		return s.token(t, func(c jwt.MapClaims) {
			if val == nil {
				delete(c, k)
			} else {
				c[k] = val
			}
		})
	}
	good := strings.Split(s.token(t, nil), ".")
	body := s.claims()
	body["sub"] = "somebody else"
	changed := strings.Split(sign(t, jwt.SigningMethodRS256, "one", other, body), ".")

	for name, c := range map[string]struct {
		token string
		want  error
	}{
		"for another application":              {with("aud", "somebody-elses-app"), ErrInvalid},
		"for no application":                   {with("aud", nil), ErrInvalid},
		"run out":                              {with("exp", time.Now().Add(-leeway-5*time.Second).Unix()), ErrInvalid},
		"the notice of a sign-out":             {with("events", map[string]any{"http://schemas.openid.net/event/backchannel-logout": map[string]any{}}), ErrInvalid},
		"without an end":                       {with("exp", nil), ErrInvalid},
		"not valid yet":                        {with("nbf", time.Now().Add(time.Hour).Unix()), ErrInvalid},
		"naming nobody":                        {with("sub", nil), ErrInvalid},
		"somebody acting for the person":       {with("act", map[string]any{"sub": "another"}), ErrInvalid},
		"signed by another key":                {sign(t, jwt.SigningMethodRS256, "one", other, s.claims()), ErrInvalid},
		"naming a key the server has not":      {sign(t, jwt.SigningMethodRS256, "made-up", other, s.claims()), ErrInvalid},
		"naming no key":                        {sign(t, jwt.SigningMethodRS256, "", s.rsa, s.claims()), ErrInvalid},
		"not signed":                           {sign(t, jwt.SigningMethodNone, "one", jwt.UnsafeAllowNoneSignatureType, s.claims()), ErrInvalid},
		"the public key used as a secret":      {sign(t, jwt.SigningMethodHS256, "one", public, s.claims()), ErrInvalid},
		"signed another way than its key's":    {sign(t, jwt.SigningMethodPS256, "one", s.rsa, s.claims()), ErrInvalid},
		"changed after it was signed":          {good[0] + "." + changed[1] + "." + good[2], ErrInvalid},
		"of another server":                    {with("iss", "https://elsewhere.example/app/"), ErrNotOurs},
		"of the server without its last slash": {with("iss", strings.TrimRight(s.issuer, "/")), ErrNotOurs},
		"not a token":                          {"nonsense", ErrNotOurs},
	} {
		id, _, err := s.verifier(t).Verify(context.Background(), c.token)
		if !errors.Is(err, c.want) || id != "" {
			t.Errorf("%s: %q %v, want %v", name, id, err, c.want)
		}
	}
}

func TestAnotherServersTokenDoesNotWaitOnThisOne(t *testing.T) {
	s := newServer(t)
	s.down.Store(true)
	token := s.token(t, func(c jwt.MapClaims) { c["iss"] = "https://elsewhere.example/" })
	if _, _, err := s.verifier(t).Verify(context.Background(), token); !errors.Is(err, ErrNotOurs) {
		t.Fatal(err)
	}
}

func TestTheKeysAreReadAgain(t *testing.T) {
	s := newServer(t)
	v := s.verifier(t)
	now := time.Now()
	v.keys.now = func() time.Time { return now }
	verify := func(token string) error {
		_, _, err := v.Verify(context.Background(), token)
		return err
	}
	if err := verify(s.token(t, nil)); err != nil {
		t.Fatal(err)
	}

	// made-up keys do not make it ask again and again
	next, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	renewed := sign(t, jwt.SigningMethodRS256, "two", next, s.claims())
	for range 5 {
		if err := verify(renewed); !errors.Is(err, ErrInvalid) {
			t.Fatal(err)
		}
	}
	if n := s.asked.Load(); n != 1 {
		t.Fatalf("read %d times", n)
	}

	// a new key is taken once the pause is over, and a withdrawn one is not
	s.keys.Store([]map[string]any{rsaJWK("two", next)})
	now = now.Add(keysPause)
	if err := verify(renewed); err != nil {
		t.Fatalf("the server's new key: %v", err)
	}
	if err := verify(s.token(t, nil)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("the withdrawn key: %v", err)
	}

	// the server is down: what is held still serves, a day at most
	s.down.Store(true)
	now = now.Add(2 * time.Hour)
	if err := verify(renewed); err != nil {
		t.Fatalf("known key, server down: %v", err)
	}
	if err := verify(s.token(t, nil)); !errors.Is(err, ErrNoKeys) {
		t.Fatalf("unknown key, server down: %v", err)
	}
	now = now.Add(keysUsable)
	if err := verify(renewed); !errors.Is(err, ErrNoKeys) {
		t.Fatalf("a day on: %v", err)
	}
	s.down.Store(false)
	now = now.Add(keysPause)
	if err := verify(renewed); err != nil {
		t.Fatalf("the server is back: %v", err)
	}
}

// Nobody has to show the new key for the old one to stop counting.
func TestAWithdrawnKeyStopsCountingWithinTheHour(t *testing.T) {
	s := newServer(t)
	v := s.verifier(t)
	now := time.Now()
	v.keys.now = func() time.Time { return now }
	if _, _, err := v.Verify(context.Background(), s.token(t, nil)); err != nil {
		t.Fatal(err)
	}
	next, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	s.keys.Store([]map[string]any{rsaJWK("two", next)})
	now = now.Add(keysFresh + time.Second)
	// this call sets the reading off, and does not wait for it
	if _, _, err := v.Verify(context.Background(), s.token(t, nil)); err != nil {
		t.Fatal(err)
	}
	v.keys.reading.Lock()
	v.keys.reading.Unlock()
	if _, _, err := v.Verify(context.Background(), s.token(t, nil)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("still taken: %v", err)
	}
}

func TestAServerThatCallsItselfSomethingElse(t *testing.T) {
	s := newServer(t)
	v := s.verifier(t)
	token := s.token(t, nil)
	s.issuer = "https://elsewhere.example/"
	if _, _, err := v.Verify(context.Background(), token); !errors.Is(err, ErrNoKeys) {
		t.Fatal(err)
	}
}

func TestConfigurationsThatAreRefused(t *testing.T) {
	ok := Config{Issuer: "https://signin.example/app/", Audiences: []string{"the-app"}, Role: "member"}
	if _, err := New(ok); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*Config){
		"no issuer":                          func(c *Config) { c.Issuer = "" },
		"no audience":                        func(c *Config) { c.Audiences = nil },
		"an empty audience":                  func(c *Config) { c.Audiences = []string{"the-app", " "} },
		"no role":                            func(c *Config) { c.Role = "" },
		"http elsewhere":                     func(c *Config) { c.Issuer = "http://signin.example/app/" },
		"not an address":                     func(c *Config) { c.Issuer = "signin.example" },
		"a password in it":                   func(c *Config) { c.Issuer = "https://a:b@signin.example/" },
		"the role in a field PocketBase has": func(c *Config) { c.RoleField = "tokenKey" },
		"the role in the email":              func(c *Config) { c.RoleField = "email" },
		"the subject in the email":           func(c *Config) { c.SubjectField = "email" },
		"the role as a capability":           func(c *Config) { c.RoleField = "capabilities" },
		"one field for both":                 func(c *Config) { c.RoleField, c.SubjectField = "x", "x" },
		"an address's query":                 func(c *Config) { c.Issuer = "https://signin.example/?a=b" },
	} {
		c := ok
		change(&c)
		if !c.Configured() {
			t.Errorf("%s: taken for a deployment that says nothing", name)
		}
		if _, err := New(c); err == nil {
			t.Errorf("%s: taken", name)
		}
	}
	if (Config{RoleField: "role"}).Configured() {
		t.Error("a role field alone is not a sign-in server")
	}
}

// The id is in event stores for good: this test failing means every person
// already signed in would become somebody else.
func TestACallersIDNeverChanges(t *testing.T) {
	if got := CallerID("https://signin.example/app/", "somebody"); got != "signin-412b89ddd4f01ae5fe7a55e0baf953e3" {
		t.Errorf("%q", got)
	}
	if CallerID("a", "b") == CallerID("a", "c") || CallerID("a", "b") == CallerID("c", "b") {
		t.Error("two people with one id")
	}
}

// program serves the routes a running program has, with v's sign-ins taken.
func program(t *testing.T, v *Verifier) (core.App, string) {
	t.Helper()
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Cleanup)
	for range 2 { // every start does it
		if err := v.EnsureCollection(app); err != nil {
			t.Fatal(err)
		}
	}
	for name, rule := range map[string]string{"members_read": "@request.auth.role = 'member'", "operators_read": "@request.auth.role = 'operator'"} {
		col := core.NewBaseCollection(name)
		col.ListRule = types.Pointer(rule)
		col.ViewRule = types.Pointer(rule)
		if err := app.Save(col); err != nil {
			t.Fatal(err)
		}
		if err := app.Save(core.NewRecord(col)); err != nil {
			t.Fatal(err)
		}
	}
	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	e := &core.ServeEvent{App: app, Router: router}
	Register(e, v)
	router.GET("/who", func(re *core.RequestEvent) error {
		return re.JSON(http.StatusOK, map[string]any{"id": re.Auth.Id, "collection": re.Auth.Collection().Name, "role": re.Auth.GetString("role")})
	}).Bind(apis.RequireAuth())
	router.Route("QUERY", "/follow", func(re *core.RequestEvent) error {
		_, ok := re.Request.Context().Deadline()
		return re.JSON(http.StatusOK, map[string]any{"ends": ok})
	}).Bind(apis.RequireAuth())
	router.GET("/follow", func(re *core.RequestEvent) error {
		until, ok := re.Request.Context().Deadline()
		return re.JSON(http.StatusOK, map[string]any{"ends": ok, "seconds": int(time.Until(until).Seconds())})
	}).Bind(apis.RequireAuth())
	router.GET("/superusers", func(re *core.RequestEvent) error { return re.NoContent(http.StatusNoContent) }).Bind(authverify.RequireSuperuser(nil))
	router.GET("/capable", func(re *core.RequestEvent) error { return re.NoContent(http.StatusNoContent) }).Bind(authverify.RequireCapability(nil, "ops"))
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return app, srv.URL
}

func get(t *testing.T, address, token string) (int, map[string]any) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, address, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	out := map[string]any{}
	_ = json.Unmarshal(raw, &out)
	return resp.StatusCode, out
}

func TestAPersonSignedInElsewhereIsTheCaller(t *testing.T) {
	s := newServer(t)
	app, at := program(t, s.verifier(t))

	// whatever the token claims to be, the role is the deployment's
	token := s.token(t, func(c jwt.MapClaims) {
		c["role"], c["roles"], c["groups"], c["capabilities"] = "operator", []string{"operator"}, []string{"operator"}, []string{"ops"}
		c["collectionId"], c["type"], c["id"] = "_superusers", "auth", "x"
	})
	code, who := get(t, at+"/who", token)
	if code != 200 || who["id"] != CallerID(s.issuer, "somebody") || who["collection"] != CollectionName || who["role"] != "member" {
		t.Fatalf("%d %v", code, who)
	}
	if _, again := get(t, at+"/who", s.token(t, nil)); again["id"] != who["id"] {
		t.Errorf("the next token is somebody else: %v", again)
	}
	kept, err := app.FindAllRecords(CollectionName)
	if err != nil || len(kept) != 1 {
		t.Fatalf("%d rows kept (%v)", len(kept), err)
	}
	if kept[0].Id != who["id"] || kept[0].GetString("role") != "member" || kept[0].Email() != "" {
		t.Errorf("kept: %v", kept[0].PublicExport())
	}

	for path, want := range map[string]int{"/superusers": 403, "/capable": 403} {
		if code, _ := get(t, at+path, token); code != want {
			t.Errorf("%s: %d, want %d", path, code, want)
		}
	}
	for collection, want := range map[string]float64{"members_read": 1, "operators_read": 0} {
		if _, got := get(t, at+"/api/collections/"+collection+"/records", token); got["totalItems"] != want {
			t.Errorf("%s: %v, want %v rows", collection, got, want)
		}
	}
	if _, got := get(t, at+"/follow", token); got["ends"] != true || got["seconds"].(float64) > 5*60+leeway.Seconds() {
		t.Errorf("a view goes on after the sign-in: %v", got)
	}
}

func TestATokenThatDoesNotHoldIsNobodys(t *testing.T) {
	s := newServer(t)
	_, at := program(t, s.verifier(t))
	if code, _ := get(t, at+"/who", s.token(t, func(c jwt.MapClaims) { c["aud"] = "other" })); code != 401 {
		t.Errorf("another application's: %d", code)
	}
	if code, _ := get(t, at+"/who", ""); code != 401 {
		t.Errorf("none: %d", code)
	}
}

func TestTheServerBeingDownIsNotABadSignIn(t *testing.T) {
	s := newServer(t)
	s.down.Store(true)
	app, at := program(t, s.verifier(t))
	if code, _ := get(t, at+"/who", s.token(t, nil)); code != 503 {
		t.Errorf("%d, want 503", code)
	}

	// this program's own accounts need no such server
	col, err := app.FindCollectionByNameOrId(core.CollectionNameSuperusers)
	if err != nil {
		t.Fatal(err)
	}
	rec := core.NewRecord(col)
	rec.SetEmail("own@example.test")
	rec.SetPassword("1234567890")
	if err := app.Save(rec); err != nil {
		t.Fatal(err)
	}
	own, err := rec.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}
	if code, who := get(t, at+"/who", own); code != 200 || who["id"] != rec.Id {
		t.Errorf("an account of its own: %d %v", code, who)
	}
}

func TestNobodyRegistersInTheCollection(t *testing.T) {
	_, at := program(t, newServer(t).verifier(t))
	resp, err := http.Post(at+"/api/collections/"+CollectionName+"/records", "application/json",
		strings.NewReader(`{"email":"a@example.test","password":"1234567890","passwordConfirm":"1234567890","role":"operator"}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode/100 == 2 {
		t.Errorf("registered: %d", resp.StatusCode)
	}
}

// A token of this program's own would outlast the sign-in.
func TestTheSignInIsNotTradedForALongerOne(t *testing.T) {
	s := newServer(t)
	_, at := program(t, s.verifier(t))
	token := s.token(t, func(c jwt.MapClaims) { c["refreshable"] = true })
	if code, _ := get(t, at+"/who", token); code != 200 {
		t.Fatal(code)
	}
	req, _ := http.NewRequest(http.MethodPost, at+"/api/collections/"+CollectionName+"/auth-refresh", nil)
	req.Header.Set("Authorization", token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode/100 == 2 || strings.Contains(string(raw), "token\":") {
		t.Errorf("%d %s", resp.StatusCode, raw)
	}
}

func TestTheRoleFollowsTheDeployment(t *testing.T) {
	s := newServer(t)
	v := s.verifier(t)
	_, at := program(t, v)
	get(t, at+"/who", s.token(t, nil))
	v.cfg.Role = "operator"
	if _, got := get(t, at+"/api/collections/operators_read/records", s.token(t, nil)); got["totalItems"] != 1.0 {
		t.Errorf("the role given now does not count: %v", got)
	}
}

func TestTwoFirstCallsAtOnce(t *testing.T) {
	s := newServer(t)
	app, at := program(t, s.verifier(t))
	token := s.token(t, nil)
	codes := make(chan int, 8)
	for range cap(codes) {
		go func() {
			req, _ := http.NewRequest(http.MethodGet, at+"/who", nil)
			req.Header.Set("Authorization", token)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				codes <- 0
				return
			}
			resp.Body.Close()
			codes <- resp.StatusCode
		}()
	}
	for range cap(codes) {
		if code := <-codes; code != 200 {
			t.Errorf("%d", code)
		}
	}
	if n, _ := app.CountRecords(CollectionName); n != 1 {
		t.Errorf("%d rows for one person", n)
	}
}

func TestAKnownKeyNeverWaitsForTheServer(t *testing.T) {
	s := newServer(t)
	v := s.verifier(t)
	now := time.Now()
	v.keys.now = func() time.Time { return now }
	if _, _, err := v.Verify(context.Background(), s.token(t, nil)); err != nil {
		t.Fatal(err)
	}
	stuck := make(chan struct{})
	s.hang.Store(&stuck)
	defer func() { close(stuck); v.keys.reading.Lock(); v.keys.reading.Unlock() }()
	now = now.Add(keysFresh + time.Second)
	for range 3 {
		began := time.Now()
		if _, _, err := v.Verify(context.Background(), s.token(t, nil)); err != nil || time.Since(began) > time.Second {
			t.Fatalf("%v after %s", err, time.Since(began))
		}
	}
}

func TestACallerWhoGoesAwayDoesNotSpoilTheReading(t *testing.T) {
	s := newServer(t)
	gone, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := s.verifier(t).Verify(gone, s.token(t, nil)); err != nil {
		t.Fatal(err)
	}
}

func TestKeysThatAreNotTaken(t *testing.T) {
	weak, err := rsa.GenerateKey(rand.Reader, 1024)
	if err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*server) string{
		"a weak one": func(s *server) string {
			s.keys.Store([]map[string]any{rsaJWK("weak", weak)})
			return sign(t, jwt.SigningMethodRS256, "weak", weak, s.claims())
		},
		"over plain http": func(s *server) string { s.keysAt.Store("http://keys.example/"); return s.token(t, nil) },
		"somewhere else":  func(s *server) string { s.keysAt.Store(s.URL + "/moved"); return s.token(t, nil) },
	} {
		s := newServer(t)
		if _, _, err := s.verifier(t).Verify(context.Background(), change(s)); !errors.Is(err, ErrNoKeys) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func post(t *testing.T, address, token, body string) int {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, address, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

func TestPocketBasesOwnAccountRoutesAreShut(t *testing.T) {
	s := newServer(t)
	app, at := program(t, s.verifier(t))
	token := s.token(t, nil)
	col, err := app.FindCollectionByNameOrId(CollectionName)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/api/files/token", "/api/collections/" + CollectionName + "/request-email-change",
		"/api/collections/" + col.Id + "/request-email-change", "/api/collections/" + CollectionName + "/auth-refresh"} {
		if code := post(t, at+path, token, `{"newEmail":"stranger@example.test"}`); code != http.StatusForbidden {
			t.Errorf("%s: %d", path, code)
		}
	}
	if code, _ := get(t, at+"/api/collections/members_read/records", token); code != 200 {
		t.Errorf("a view: %d", code)
	}
}

func TestAnyWayOfFollowingEnds(t *testing.T) {
	s := newServer(t)
	_, at := program(t, s.verifier(t))
	req, _ := http.NewRequest("QUERY", at+"/follow", nil)
	req.Header.Set("Authorization", "bearer "+s.token(t, nil))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if raw, _ := io.ReadAll(resp.Body); !strings.Contains(string(raw), `"ends":true`) {
		t.Errorf("%d %s", resp.StatusCode, raw)
	}
}

func TestACollectionLoosenedIsShutAtTheNextStart(t *testing.T) {
	s := newServer(t)
	v := s.verifier(t)
	app, at := program(t, v)
	col, err := app.FindCollectionByNameOrId(CollectionName)
	if err != nil {
		t.Fatal(err)
	}
	col.PasswordAuth.Enabled = true
	col.CreateRule, col.ListRule, col.UpdateRule, col.AuthRule = types.Pointer(""), types.Pointer(""), types.Pointer(""), types.Pointer("")
	if err := app.Save(col); err != nil {
		t.Fatal(err)
	}
	// even before that, an account of its own there is nobody's
	rec := core.NewRecord(col)
	rec.Id = CallerID("x", "y")
	rec.SetRandomPassword()
	rec.Set("role", "operator")
	if err := app.Save(rec); err != nil {
		t.Fatal(err)
	}
	own, err := rec.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}
	if code, who := get(t, at+"/who", own); code != 401 {
		t.Errorf("a token of the program's own for that collection: %d %v", code, who)
	}
	if err := v.EnsureCollection(app); err != nil {
		t.Fatal(err)
	}
	if col, err = app.FindCollectionByNameOrId(CollectionName); err != nil {
		t.Fatal(err)
	}
	if col.PasswordAuth.Enabled || col.CreateRule != nil || col.ListRule != nil || col.UpdateRule != nil || col.AuthRule != nil {
		t.Error("still open")
	}
}

func TestACollectionSomebodyElseMadeIsNotTaken(t *testing.T) {
	for name, col := range map[string]*core.Collection{"an auth one": core.NewAuthCollection(CollectionName), "another kind": core.NewBaseCollection(CollectionName)} {
		app, err := tests.NewTestApp()
		if err != nil {
			t.Fatal(err)
		}
		if err := app.Save(col); err != nil {
			t.Fatal(err)
		}
		if err := newServer(t).verifier(t).EnsureCollection(app); err == nil {
			t.Errorf("%s: taken", name)
		}
		app.Cleanup()
	}
}

// The server names a person the same to all its applications, so where a
// deployment names a subject field, one owner id holds in every program,
// whichever application the person came in by and wherever the server is.
func TestTheSubjectFieldIsWhoTheServerSaysItIs(t *testing.T) {
	ids := map[string]bool{}
	for range 2 { // two applications, each an issuer of its own
		s := newServer(t)
		v, err := New(Config{Issuer: s.issuer, Audiences: []string{"the-app"}, Role: "member", SubjectField: "person"})
		if err != nil {
			t.Fatal(err)
		}
		app, at := program(t, v)
		id := CallerID(s.issuer, "somebody")
		if code, who := get(t, at+"/who", s.token(t, nil)); code != 200 || who["id"] != id {
			t.Errorf("%d %v", code, who)
		}
		rec, err := app.FindRecordById(CollectionName, id)
		if err != nil || rec.GetString("person") != "somebody" {
			t.Errorf("%v %v", rec, err)
		}
		ids[id] = true
	}
	if len(ids) != 2 {
		t.Error("the two were one issuer: nothing was shown")
	}
}

// A row made by v0.47.0 holds the caller's id there.
func TestAnEarlierRowIsPutRight(t *testing.T) {
	s := newServer(t)
	v, err := New(Config{Issuer: s.issuer, Audiences: []string{"the-app"}, Role: "member", SubjectField: "person"})
	if err != nil {
		t.Fatal(err)
	}
	app, at := program(t, v)
	col, err := app.FindCollectionByNameOrId(CollectionName)
	if err != nil {
		t.Fatal(err)
	}
	id := CallerID(s.issuer, "somebody")
	rec := core.NewRecord(col)
	rec.Id = id
	rec.SetRandomPassword()
	rec.Set("role", "member")
	rec.Set("person", id)
	if err := app.Save(rec); err != nil {
		t.Fatal(err)
	}
	get(t, at+"/who", s.token(t, nil))
	if rec, err = app.FindRecordById(CollectionName, id); err != nil || rec.GetString("person") != "somebody" {
		t.Errorf("%v %v", rec, err)
	}
}

// While the row cannot be put right, nobody is let in by the id it had: the
// events would name them by it for good.
func TestARowThatCannotBePutRightLetsNobodyIn(t *testing.T) {
	s := newServer(t)
	v, err := New(Config{Issuer: s.issuer, Audiences: []string{"the-app"}, Role: "member", SubjectField: "person"})
	if err != nil {
		t.Fatal(err)
	}
	app, _ := program(t, v)
	rec, err := v.record(app, "somebody")
	if err != nil {
		t.Fatal(err)
	}
	rec.Set("person", rec.Id) // as v0.47.0 did
	if err := app.Save(rec); err != nil {
		t.Fatal(err)
	}
	app.OnRecordUpdate(CollectionName).BindFunc(func(*core.RecordEvent) error { return errors.New("database is locked") })
	if got, err := v.record(app, "somebody"); err == nil {
		t.Errorf("let in as %q", got.GetString("person"))
	}
}

// An owner is compared with it in event stores for good, so it is plain: nothing
// that only looks the same, and no colon, which would let it pass for one of
// the system's own names, such as "reactor:billing".
func TestASubjectThatCannotBeAnOwnerIsRefused(t *testing.T) {
	s := newServer(t)
	cfg := Config{Issuer: s.issuer, Audiences: []string{"the-app"}, Role: "member"}
	plain, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	cfg.SubjectField = "person"
	owned, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		sub  string
		good bool
	}{
		"a hash":            {strings.Repeat("a1", 32), true},
		"a uuid":            {"0b1c-4e.f_5", true},
		"a reactor's name":  {"reactor:billing", false},
		"the longest":       {strings.Repeat("x", 128), true},
		"too long":          {strings.Repeat("x", 129), false},
		"a space before":    {" somebody", false},
		"a space in it":     {"some body", false},
		"a line's end":      {"somebody" + string(rune(10)), false},
		"a Cyrillic letter": {"s" + string(rune(0x43e)) + "mebody", false},
		"a zero":            {"somebody" + string(rune(0)), false},
	} {
		token := s.token(t, func(m jwt.MapClaims) { m["sub"] = c.sub })
		if _, _, err := owned.Verify(context.Background(), token); (err == nil) != c.good || (err != nil && !errors.Is(err, ErrInvalid)) {
			t.Errorf("%s: %v", name, err)
		}
		if _, _, err := plain.Verify(context.Background(), token); err != nil {
			t.Errorf("%s, with no subject field: %v", name, err)
		}
	}
}
