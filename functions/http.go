package functions

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sync"

	"github.com/dop251/goja"
	"github.com/pocketbase/pocketbase/apis"
	"github.com/pocketbase/pocketbase/core"

	"github.com/jamestryand/pocketcqrs/caller"
)

// HTTPRegistry holds the HTTP-triggered functions.
type HTTPRegistry struct {
	// Callers says who is calling: a function is given the subject id its
	// caller's reads and commands go by. Set before the routes are served.
	Callers caller.Names

	runtime *GojaRuntime
	mu      sync.RWMutex
	fns     map[string]*goja.Program
}

// NewHTTPRegistry creates an empty registry bound to runtime.
func NewHTTPRegistry(runtime *GojaRuntime) *HTTPRegistry {
	return &HTTPRegistry{runtime: runtime, fns: map[string]*goja.Program{}}
}

func (r *HTTPRegistry) register(name string, prog *goja.Program) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.fns[name] = prog
}

// get returns the compiled function for name (nil when absent).
func (r *HTTPRegistry) get(name string) (*goja.Program, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	prog, ok := r.fns[name]
	return prog, ok
}

// ReplaceFrom swaps the whole function map for other's (hot reload): the
// registry identity — captured by the route handlers at serve time — is
// preserved, so bound routes start serving the new code immediately.
func (r *HTTPRegistry) ReplaceFrom(other *HTTPRegistry) {
	other.mu.RLock()
	fns := other.fns
	other.mu.RUnlock()
	r.mu.Lock()
	defer r.mu.Unlock()
	r.fns = fns
}

// Names returns the registered function names (their /api/fn/ paths).
func (r *HTTPRegistry) Names() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, 0, len(r.fns))
	for name := range r.fns {
		out = append(out, name)
	}
	return out
}

// RegisterHTTPRoutes binds:
//
//	POST|GET /api/fn/{name}
//
// The function must define handle(request); its return value becomes the
// response: an object {status, body, headers} is honored as-is, anything
// else is returned as the JSON body with 200. requireAuth applies
// PocketBase's standard auth middleware (the auth record, if any, is
// exposed to the function as request.auth: id, collection, and subject, the id
// an owner is compared with, "" for a caller without one).
func RegisterHTTPRoutes(e *core.ServeEvent, reg *HTTPRegistry, requireAuth bool) {
	handler := func(re *core.RequestEvent) error {
		name := re.Request.PathValue("name")
		prog, ok := reg.get(name)
		if !ok {
			return apis.NewNotFoundError("unknown function: "+name, nil)
		}

		req, err := buildRequest(re, reg.Callers)
		if err != nil {
			return apis.NewBadRequestError("failed reading request body", err)
		}

		result, err := reg.runtime.runHTTP(name, prog, req)
		if err != nil {
			reg.runtime.logger("function failed", "function", name, "error", err)
			return re.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
		}

		status, body, headers := shapeResponse(result)
		for k, v := range headers {
			re.Response.Header().Set(k, v)
		}
		return re.JSON(status, body)
	}

	post := e.Router.POST("/api/fn/{name}", handler)
	get := e.Router.GET("/api/fn/{name}", handler)
	if requireAuth {
		post.Bind(apis.RequireAuth())
		get.Bind(apis.RequireAuth())
	}
}

// buildRequest maps the incoming HTTP request to the JS `request` object.
func buildRequest(re *core.RequestEvent, who caller.Names) (map[string]any, error) {
	var bodyText string
	if re.Request.Body != nil {
		raw, err := io.ReadAll(re.Request.Body)
		if err != nil {
			return nil, err
		}
		bodyText = string(raw)
	}
	var bodyJSON any
	if bodyText != "" {
		if err := json.Unmarshal([]byte(bodyText), &bodyJSON); err != nil {
			bodyJSON = nil // not JSON; exposed as request.bodyText only
		}
	}

	query := map[string]any{}
	for k, vs := range re.Request.URL.Query() {
		if len(vs) == 1 {
			query[k] = vs[0]
		} else {
			query[k] = vs
		}
	}

	headers := map[string]string{}
	for k := range re.Request.Header {
		headers[k] = re.Request.Header.Get(k)
	}

	var auth any
	if re.Auth != nil {
		auth = map[string]any{
			"id":         re.Auth.Id,
			"collection": re.Auth.Collection().Name,
			"subject":    who.Subject(re.Auth),
		}
	}

	return map[string]any{
		"method":   re.Request.Method,
		"path":     re.Request.URL.Path,
		"query":    query,
		"headers":  headers,
		"body":     bodyJSON,
		"bodyText": bodyText,
		"auth":     auth,
	}, nil
}

// runHTTP executes the script and calls its handle(request) function.
func (r *GojaRuntime) runHTTP(name string, prog *goja.Program, req map[string]any) (result any, err error) {
	defer func() {
		if rec := recover(); rec != nil {
			result = nil
			err = fmt.Errorf("%v", rec)
		}
	}()

	// NO $http HERE, deliberately — newVM, not newOutboundVM.
	//
	// An HTTP function is effect-tier like an event or cron function, but it
	// is the only one driven by an inbound REQUEST. The consumer engine runs
	// its consumers serially, so outbound concurrency from the event and cron
	// paths is bounded by how many consumers exist. Request-driven
	// concurrency is bounded by nothing: N simultaneous callers make N VMs,
	// each able to block on a third party, which is the starvation the
	// outbound cap exists to prevent — reachable unauthenticated under
	// --cqrsAllowAnonymous. A route that needs a third party should record an
	// event and let an effect or reactor make the call.
	vm, timer := r.newVM(name)
	defer timer.Stop()

	vm.Set("request", req)
	if _, err := vm.RunProgram(prog); err != nil {
		return nil, err
	}

	handle, ok := goja.AssertFunction(vm.Get("handle"))
	if !ok {
		return nil, fmt.Errorf("function %s does not define handle(request)", name)
	}

	v, err := handle(goja.Undefined(), vm.ToValue(req))
	if err != nil {
		return nil, err
	}
	return v.Export(), nil
}

// shapeResponse interprets the handle() return value.
func shapeResponse(result any) (status int, body any, headers map[string]string) {
	status = http.StatusOK
	body = result
	headers = map[string]string{}

	m, ok := result.(map[string]any)
	if !ok {
		return status, body, headers
	}

	if s, ok := m["status"]; ok {
		switch v := s.(type) {
		case int64:
			status = int(v)
		case float64:
			status = int(v)
		case int:
			status = v
		}
	}
	if b, ok := m["body"]; ok {
		body = b
	}
	if h, ok := m["headers"].(map[string]any); ok {
		for k, v := range h {
			headers[k] = fmt.Sprint(v)
		}
	}
	return status, body, headers
}
