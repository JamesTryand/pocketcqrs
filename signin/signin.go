// Package signin accepts a person's sign-in from an OpenID Connect server the
// deployment names, passed on by a frontend.
//
// A frontend is a program of its own: it signs the person in, and sends the
// server's access token as the bearer token of every request it makes for them.
// PocketBase knows only tokens it issued itself, so without this package each
// program needs a sign-in of its own.
//
// What is checked, and against what:
//
//   - The signature, with the keys the configured issuer publishes. Only
//     public-key methods are taken: "none", and a shared secret, are refused.
//   - The issuer, exactly; that the token is for one of the configured
//     audiences (any other application of the same server gets genuine tokens
//     too); and that it has not run out. A token with no end is refused.
//   - That nobody acts for the person (an "act" claim, RFC 8693): the event
//     would name the wrong one of the two. Nor is the notice taken that a server
//     sends round when somebody signs out. An id token of the same server and
//     application is: it says the same of the same person.
//
// Who the caller is: where the deployment names a subject field, the server's own
// subject, which every program it signs people in to knows them by. Without one,
// an id made from the issuer and the subject (CallerID), the same on every node
// and for good, that no account of this program can have.
// Their role is the one the deployment gives everyone who signs in this way.
// Nothing else in the token is read: not a role, a group, a name or an address.
//
// What is kept is that id, the subject field and the role (CollectionName). Which server, which audience and which role are the
// deployment's, never the model's.
package signin

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/pocketbase/pocketbase/core"
)

var (
	// ErrNotOurs is a token this package has no say in: not one of the
	// configured issuer's.
	ErrNotOurs = errors.New("signin: not a token of the configured sign-in server")
	// ErrInvalid is a definitive no.
	ErrInvalid = errors.New("signin: token refused")
	// ErrNoKeys means no verdict could be reached: the sign-in server's keys
	// could not be read.
	ErrNoKeys = errors.New("signin: the sign-in server's keys cannot be read")
)

// methods are the signatures taken: public-key ones only.
var methods = []string{"RS256", "RS384", "RS512", "PS256", "PS384", "PS512", "ES256", "ES384", "ES512"}

// takenFields mean something else on an auth record: PocketBase's own, and the
// one that opens the ops routes (authverify.RequireCapability).
var takenFields = []string{core.FieldNameId, core.FieldNameEmail, core.FieldNameEmailVisibility, core.FieldNameVerified,
	core.FieldNameTokenKey, core.FieldNamePassword, core.FieldNameCollectionId, core.FieldNameCollectionName, core.FieldNameExpand, "capabilities"}

// leeway allows for two machines' clocks.
const leeway = 30 * time.Second

// Config is what a deployment says about its sign-in server.
type Config struct {
	// Issuer is the server's issuer, exactly as its tokens name it. Its keys
	// are found through <Issuer>/.well-known/openid-configuration.
	Issuer string
	// Audiences are the applications whose tokens are taken: a frontend's
	// client id, usually. A token for any one of them will do.
	Audiences []string
	// Role is what everyone who signs in this way has here.
	Role string
	// RoleField and SubjectField are the auth-record fields a caller's role
	// and data-subject id are read from (--cqrsRoleField, --cqrsSubjectField).
	RoleField, SubjectField string
}

// Configured reports whether the deployment says anything about a sign-in
// server; what it says may still be refused by New.
func (c Config) Configured() bool {
	return c.Issuer != "" || len(c.Audiences) > 0 || c.Role != ""
}

// Verifier checks tokens of one sign-in server.
type Verifier struct {
	cfg    Config
	keys   *keySet
	parser *jwt.Parser
}

// New refuses a configuration that would let in more than was meant, before
// anything is served. It does not reach for the server: a program starts
// whether or not its sign-in server is up.
func New(cfg Config) (*Verifier, error) {
	if cfg.Issuer == "" {
		return nil, errors.New("signin: a sign-in server needs its issuer")
	}
	u, err := url.Parse(cfg.Issuer)
	if err != nil || u.Host == "" || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		return nil, errors.New("signin: the issuer is not a plain web address")
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && loopback(u.Hostname())) {
		return nil, errors.New("signin: the issuer must be https (http is taken for this machine only)")
	}
	if len(cfg.Audiences) == 0 {
		return nil, errors.New("signin: name the audience: without it a token for any other application of the same server would be taken")
	}
	for _, a := range cfg.Audiences {
		if strings.TrimSpace(a) == "" {
			return nil, errors.New("signin: an audience is empty")
		}
	}
	if cfg.Role == "" {
		return nil, errors.New("signin: name the role of whoever signs in this way")
	}
	if cfg.RoleField == "" {
		cfg.RoleField = "role"
	}
	if cfg.SubjectField == core.FieldNameId {
		cfg.SubjectField = "" // the row's own id is what it is anyway
	}
	for _, f := range []string{cfg.RoleField, cfg.SubjectField} {
		if slices.Contains(takenFields, f) {
			return nil, fmt.Errorf("signin: %q cannot hold a caller's role or subject here: it has a meaning of its own", f)
		}
	}
	if cfg.RoleField == cfg.SubjectField {
		return nil, errors.New("signin: one field cannot hold both a caller's role and their subject")
	}
	return &Verifier{
		cfg:  cfg,
		keys: newKeySet(cfg.Issuer),
		parser: jwt.NewParser(
			jwt.WithValidMethods(methods),
			jwt.WithIssuer(cfg.Issuer),
			jwt.WithAudience(cfg.Audiences...),
			jwt.WithExpirationRequired(),
			jwt.WithIssuedAt(),
			jwt.WithLeeway(leeway)),
	}, nil
}

func loopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

type claims struct {
	jwt.RegisteredClaims
	Act    any `json:"act"`
	Events any `json:"events"`
}

// Verify answers who a token says is calling, and until when.
func (v *Verifier) Verify(ctx context.Context, token string) (callerID string, until time.Time, err error) {
	subject, until, err := v.subject(ctx, token)
	if err != nil {
		return "", time.Time{}, err
	}
	return CallerID(v.cfg.Issuer, subject), until, nil
}

// subjects are what an owner may be called, where a deployment names a subject
// field: nothing that only looks like another, and no colon, which the system's
// own names have ("reactor:billing").
var subjects = regexp.MustCompile("^[A-Za-z0-9._-]{1,128}$")

// subject answers what the server calls the person a token is for.
func (v *Verifier) subject(ctx context.Context, token string) (subject string, until time.Time, err error) {
	// read before anything is trusted, and only to leave other tokens alone:
	// this program's own name no issuer, and must not wait on the server
	var said jwt.RegisteredClaims
	if _, _, err := jwt.NewParser().ParseUnverified(token, &said); err != nil || said.Issuer != v.cfg.Issuer {
		return "", time.Time{}, ErrNotOurs
	}

	var c claims
	_, err = v.parser.ParseWithClaims(token, &c, func(t *jwt.Token) (any, error) {
		kid, _ := t.Header["kid"].(string)
		return v.keys.find(ctx, kid, t.Method.Alg())
	})
	switch {
	case errors.Is(err, ErrNoKeys):
		return "", time.Time{}, err
	case err != nil:
		return "", time.Time{}, fmt.Errorf("%w: %v", ErrInvalid, err)
	case c.Subject == "":
		return "", time.Time{}, fmt.Errorf("%w: it names nobody", ErrInvalid)
	case v.cfg.SubjectField != "" && !subjects.MatchString(c.Subject):
		return "", time.Time{}, fmt.Errorf("%w: what it calls the person cannot be an owner here", ErrInvalid)
	case c.Act != nil:
		return "", time.Time{}, fmt.Errorf("%w: somebody acts for the person it names", ErrInvalid)
	case c.Events != nil:
		// what a server sends round when somebody signs out (a security event,
		// RFC 8417): it tells of a person, it does not speak for them
		return "", time.Time{}, fmt.Errorf("%w: it is a notice, not a sign-in", ErrInvalid)
	}
	return c.Subject, c.ExpiresAt.Time, nil
}

const (
	idPattern = "signin-[0-9a-f]{32}"
	idLength  = len("signin-") + 32
)

// CallerID is the id of a person's row in this program, and, where no
// Config.SubjectField is named, what events record as the actor and what an
// owner is compared with. It is kept in event stores for good, so
// it never changes for one issuer and subject, and changing either makes
// another person. The prefix keeps it from ever being a local account's id.
func CallerID(issuer, subject string) string {
	sum := sha256.Sum256([]byte(issuer + "\n" + subject))
	return "signin-" + hex.EncodeToString(sum[:16])
}
