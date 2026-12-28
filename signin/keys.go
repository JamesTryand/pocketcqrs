package signin

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	// keysFresh is how long keys are used before the next call sets off another
	// reading, so a key the server withdraws stops being taken. That call, and
	// any other with a known key, does not wait for it.
	keysFresh = time.Hour
	// keysUsable is how long they are still used when they cannot be read again.
	keysUsable = 24 * time.Hour
	// keysPause is the least time between two readings, whatever is asked: a
	// token naming a made-up key must not make this program flood the server.
	keysPause = 10 * time.Second

	maxDocument = 1 << 20
)

type publicKey struct {
	key crypto.PublicKey
	alg string // "" when the server does not say
}

// keySet is the issuer's published keys, read when first needed.
type keySet struct {
	issuer string
	client *http.Client
	now    func() time.Time

	reading sync.Mutex // held while the server is asked

	mu     sync.RWMutex
	byID   map[string]publicKey
	read   time.Time // when byID was read
	tried  time.Time // when the server was last asked
	failed error     // what came of that
}

func newKeySet(issuer string) *keySet {
	return &keySet{issuer: issuer, now: time.Now, client: &http.Client{
		Timeout: 5 * time.Second,
		// the addresses are the server's own; being sent elsewhere is not an answer
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// find is the key a token names, for the method it is signed with.
func (s *keySet) find(ctx context.Context, kid, alg string) (crypto.PublicKey, error) {
	if kid == "" {
		return nil, errors.New("it names no key")
	}
	k, known, fresh := s.held(kid)
	switch {
	case !known:
		s.reading.Lock()
		s.readAgain(ctx)
		s.reading.Unlock()
		k, known, _ = s.held(kid)
	case !fresh && s.reading.TryLock():
		go func() {
			defer s.reading.Unlock()
			s.readAgain(ctx)
		}()
	}
	if !known {
		s.mu.RLock()
		defer s.mu.RUnlock()
		if s.failed != nil {
			return nil, fmt.Errorf("%w: %v", ErrNoKeys, s.failed)
		}
		return nil, errors.New("it names a key the server does not have")
	}
	if k.alg != "" && k.alg != alg {
		return nil, errors.New("it is signed another way than its key is for")
	}
	return k.key, nil
}

func (s *keySet) held(kid string) (k publicKey, known, fresh bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	age := s.now().Sub(s.read)
	if s.byID == nil || age > keysUsable {
		return publicKey{}, false, false
	}
	k, known = s.byID[kid]
	return k, known, age <= keysFresh
}

// readAgain asks the server. The caller holds s.reading.
func (s *keySet) readAgain(ctx context.Context) {
	s.mu.RLock()
	wait := !s.tried.IsZero() && s.now().Sub(s.tried) < keysPause
	s.mu.RUnlock()
	if wait {
		return // someone has just asked; what they got is what there is
	}
	// a caller who goes away must not leave the others without an answer
	byID, err := s.fetch(context.WithoutCancel(ctx))
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tried, s.failed = s.now(), err
	if err == nil {
		s.byID, s.read = byID, s.tried
	}
}

func (s *keySet) fetch(ctx context.Context) (map[string]publicKey, error) {
	var about struct {
		Issuer string `json:"issuer"`
		Keys   string `json:"jwks_uri"`
	}
	if err := s.get(ctx, strings.TrimRight(s.issuer, "/")+"/.well-known/openid-configuration", &about); err != nil {
		return nil, err
	}
	if about.Issuer != s.issuer {
		return nil, fmt.Errorf("the server calls itself %q, not %q", about.Issuer, s.issuer)
	}
	if u, err := url.Parse(about.Keys); err != nil || (u.Scheme != "https" && !(u.Scheme == "http" && loopback(u.Hostname()))) {
		return nil, errors.New("the server's keys are not at an https address")
	}
	var set struct {
		Keys []jwk `json:"keys"`
	}
	if err := s.get(ctx, about.Keys, &set); err != nil {
		return nil, err
	}
	out := map[string]publicKey{}
	for _, j := range set.Keys {
		if j.ID == "" || (j.Use != "" && j.Use != "sig") {
			continue
		}
		if key, err := j.public(); err == nil { // one of a kind not taken here is not a fault of the rest
			out[j.ID] = publicKey{key: key, alg: j.Alg}
		}
	}
	if len(out) == 0 {
		return nil, errors.New("the server publishes no key that can be used")
	}
	return out, nil
}

func (s *keySet) get(ctx context.Context, address string, into any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return err
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s answered %d", address, resp.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, maxDocument)).Decode(into)
}

type jwk struct {
	ID    string `json:"kid"`
	Type  string `json:"kty"`
	Use   string `json:"use"`
	Alg   string `json:"alg"`
	N     string `json:"n"`
	E     string `json:"e"`
	Curve string `json:"crv"`
	X     string `json:"x"`
	Y     string `json:"y"`
}

func (j jwk) public() (crypto.PublicKey, error) {
	switch j.Type {
	case "RSA":
		n, err := number(j.N)
		if err != nil {
			return nil, err
		}
		e, err := number(j.E)
		if err != nil {
			return nil, err
		}
		if n.BitLen() < 2048 || !e.IsInt64() || e.Int64() < 3 || e.Int64() > 1<<31-1 || e.Bit(0) == 0 {
			return nil, errors.New("an RSA key too weak to trust")
		}
		return &rsa.PublicKey{N: n, E: int(e.Int64())}, nil
	case "EC":
		curve, ok := map[string]elliptic.Curve{"P-256": elliptic.P256(), "P-384": elliptic.P384(), "P-521": elliptic.P521()}[j.Curve]
		if !ok {
			return nil, fmt.Errorf("curve %q", j.Curve)
		}
		x, err := number(j.X)
		if err != nil {
			return nil, err
		}
		y, err := number(j.Y)
		if err != nil {
			return nil, err
		}
		key := &ecdsa.PublicKey{Curve: curve, X: x, Y: y}
		if _, err := key.ECDH(); err != nil { // refuses a point not on the curve
			return nil, err
		}
		return key, nil
	}
	return nil, fmt.Errorf("key type %q", j.Type)
}

func number(s string) (*big.Int, error) {
	b, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(s, "="))
	if err != nil || len(b) == 0 {
		return nil, errors.New("not a number")
	}
	return new(big.Int).SetBytes(b), nil
}
