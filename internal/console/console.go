// Package console serves the wecert-k8s console: a single page and a JSON
// API for viewing and managing DomainCertificates.
//
// The console is part of the controller process. It is protected by a token
// and is meant to be reached through `kubectl port-forward` or a private
// Service, not from the public internet.
package console

import (
	"context"
	"crypto/subtle"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/go-logr/logr"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// consoleHTML is the console page. __WECERT_SNAPSHOT__ is replaced by null
// for the live page and by the current data for a snapshot.
//
//go:embed assets/console.html
var consoleHTML string

// snapshotPlaceholder is replaced in the page.
const snapshotPlaceholder = "__WECERT_SNAPSHOT__"

// Options configures the console.
type Options struct {
	// BindAddress is the address the console listens on.
	BindAddress string
	// Token protects the console. Requests carry it as a Bearer token or in
	// the X-Wecert-Token header. The console is disabled when it is empty.
	Token string
	// Cached reads DomainCertificates and ClusterIssuers through the
	// manager's cache.
	Cached client.Reader
	// Direct reaches the API server without the cache. It is used for
	// Secrets and events, and for creating and deleting.
	Direct client.Client
	// PrivateIssuerName and ACMEIssuerName are the ClusterIssuers the chart creates.
	PrivateIssuerName string
	ACMEIssuerName    string
	// RootCANamespace and RootCASecretName are where the private root CA is stored.
	RootCANamespace  string
	RootCASecretName string
	// Log receives one line per request.
	Log logr.Logger
}

// Server is the console.
type Server struct {
	opts Options
}

// New returns a console with the given options.
func New(opts Options) *Server {
	if opts.Log.GetSink() == nil {
		opts.Log = logr.Discard()
	}
	return &Server{opts: opts}
}

// Start serves the console until ctx is cancelled.
func (s *Server) Start(ctx context.Context) error {
	srv := &http.Server{
		Addr:              s.opts.BindAddress,
		Handler:           s.handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
	}()
	s.opts.Log.Info("console listening", "address", s.opts.BindAddress)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("serve the console on %s: %w", s.opts.BindAddress, err)
	}
	return nil
}

// handler builds the router with its middleware.
func (s *Server) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/console", http.StatusFound)
	})
	mux.HandleFunc("GET /console", s.page)
	mux.HandleFunc("GET /api/inventory", s.inventory)
	mux.HandleFunc("GET /api/domaincertificates/{namespace}/{name}", s.detail)
	mux.HandleFunc("POST /api/domaincertificates", s.create)
	mux.HandleFunc("DELETE /api/domaincertificates/{namespace}/{name}", s.delete)
	mux.HandleFunc("GET /api/root-ca", s.rootCA)
	mux.HandleFunc("GET /api/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	return s.logged(s.authenticated(mux))
}

// authenticated lets the page through and protects the API. The page itself
// holds no data: the browser asks for the token and sends it with every request.
func (s *Server) authenticated(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/api/") || s.authorized(r) {
			next.ServeHTTP(w, r)
			return
		}
		writeJSON(w, http.StatusUnauthorized, errorBody{"A valid token is required. Send it as Authorization: Bearer <token> or X-Wecert-Token."})
	})
}

// authorized reports whether the request carries the console token.
func (s *Server) authorized(r *http.Request) bool {
	token := ""
	if scheme, value, ok := strings.Cut(r.Header.Get("Authorization"), " "); ok && strings.EqualFold(scheme, "Bearer") {
		token = value
	}
	if header := r.Header.Get("X-Wecert-Token"); header != "" {
		token = header
	}
	return token != "" && s.opts.Token != "" &&
		subtle.ConstantTimeCompare([]byte(token), []byte(s.opts.Token)) == 1
}

// statusRecorder remembers the status code for the access log.
type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

// logged writes one line per request: method, path, status and duration.
// The token is never logged.
func (s *Server) logged(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		recorder := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(recorder, r)
		s.opts.Log.Info("console request", "method", r.Method, "path", r.URL.Path,
			"status", recorder.status, "duration", time.Since(start).Round(time.Millisecond).String())
	})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

type errorBody struct {
	Error string `json:"error"`
}
