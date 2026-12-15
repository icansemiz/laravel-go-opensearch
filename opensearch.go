// Package opensearch registers OpenSearch as a Laravel for Go search engine.
// Add opensearch.New() to laravel.Options.Packages and set SEARCH_ENGINE=opensearch.
package opensearch

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/httpclient"
	"go.laravel.com/search"

	"github.com/icansemiz/laravel-go-opensearch/internal/client"
	"github.com/icansemiz/laravel-go-opensearch/internal/indices"
)

// Config holds connection and indexing settings. Transport can supply a private
// CA, client certificate or request signer. Leave it nil to use Laravel's client.
type Config struct {
	Host      string            `json:"host"`
	Username  string            `json:"username"`
	Password  string            `json:"-"`
	Timeout   time.Duration     `json:"-"`
	Refresh   string            `json:"refresh"`
	Transport http.RoundTripper `json:"-"`
	// Settings holds native OpenSearch index settings, including analysis.
	Settings Settings `json:"settings"`
	// Resolve may override the configuration per operation and logical index.
	// The index is empty for cluster-level operations.
	Resolve func(context.Context, string, *Config) error `json:"-"`
}

type provider struct {
	configure []func(*Config)
}

// New returns a Laravel package. Callbacks run after reading OPENSEARCH_*
// settings, once for each application that installs the package.
func New(configure ...func(*Config)) laravel.Package {
	return provider{configure: configure}
}

func (p provider) Register(app *laravel.Registrar) error {
	env := app.Env()
	cfg := Config{
		Host:     env.String("OPENSEARCH_HOST", "http://localhost:9200"),
		Username: env.String("OPENSEARCH_USERNAME", ""),
		Password: env.String("OPENSEARCH_PASSWORD", ""),
		Timeout:  env.Value("OPENSEARCH_TIMEOUT", 30*time.Second, time.ParseDuration),
		Refresh:  env.String("OPENSEARCH_REFRESH", "false"),
		Settings: Settings{},
	}
	for key, variable := range map[string]string{
		"number_of_shards":   "OPENSEARCH_SHARDS",
		"number_of_replicas": "OPENSEARCH_REPLICAS",
	} {
		if _, ok := env.Lookup(variable); ok {
			cfg.Settings[key] = env.Int(variable, 0)
		}
	}
	if interval, ok := env.Lookup("OPENSEARCH_REFRESH_INTERVAL"); ok {
		cfg.Settings["refresh_interval"] = interval
	}
	for _, configure := range p.configure {
		configure(&cfg)
	}

	engine, err := NewEngine(cfg)
	if err != nil {
		return err
	}
	app.SearchEngine("opensearch", engine)
	app.Services(engine)
	app.Commands(&reindexCommand{})
	return nil
}

// From returns the OpenSearch engine registered by New for this application.
func From(ctx context.Context) *Engine {
	return laravel.ServicesOf[*Engine](ctx)
}

// Engine implements search.Engine. Its methods take a Laravel application
// context so requests use the application's HTTP client and test fakes.
type Engine struct {
	api     *client.Client
	indices indices.Manager
	cfg     Config
}

var _ search.Engine = (*Engine)(nil)

// NewEngine builds an engine for manual registration. Most applications use New.
func NewEngine(cfg Config) (*Engine, error) {
	host := cmp.Or(cfg.Host, "http://localhost:9200")
	u, err := url.Parse(host)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" ||
		u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return nil, errors.New("opensearch: OPENSEARCH_HOST must be an HTTP(S) URL without credentials, query or fragment")
	}
	if (cfg.Username == "") != (cfg.Password == "") || strings.Contains(cfg.Username, ":") {
		return nil, errors.New("opensearch: provide both OPENSEARCH_USERNAME (without a colon) and OPENSEARCH_PASSWORD for basic authentication")
	}
	if cfg.Timeout < 0 {
		return nil, errors.New("opensearch: OPENSEARCH_TIMEOUT cannot be negative")
	}
	refresh := cmp.Or(cfg.Refresh, "false")
	switch refresh {
	case "false", "true", "wait_for":
	default:
		return nil, errors.New("opensearch: OPENSEARCH_REFRESH must be false, true or wait_for")
	}

	httpClient := httpclient.BaseURL(strings.TrimRight(host, "/")).AcceptJSON().
		Timeout(cmp.Or(cfg.Timeout, 30*time.Second)).
		CheckRedirect(func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse })
	if cfg.Username != "" {
		httpClient = httpClient.BasicAuth(cfg.Username, cfg.Password)
	}
	if cfg.Transport != nil {
		httpClient = httpClient.Transport(cfg.Transport)
	}
	cfg.Settings, err = normalize(cfg.Settings, false)
	if err != nil {
		return nil, err
	}
	cfg.Host, cfg.Refresh, cfg.Timeout = host, refresh, cmp.Or(cfg.Timeout, 30*time.Second)
	api := &client.Client{HTTP: httpClient}
	return &Engine{
		api:     api,
		indices: indices.Manager{API: api, Settings: cfg.Settings},
		cfg:     cfg,
	}, nil
}

func (e *Engine) resolve(ctx context.Context, index string) (*Engine, error) {
	if e.cfg.Resolve == nil {
		return e, nil
	}
	cfg := e.cfg
	cfg.Resolve = nil
	settings, err := normalize(cfg.Settings, false)
	if err != nil {
		return nil, err
	}
	cfg.Settings = settings
	if err := e.cfg.Resolve(ctx, index, &cfg); err != nil {
		return nil, fmt.Errorf("opensearch: loading configuration: %w", err)
	}
	cfg.Resolve = nil
	return NewEngine(cfg)
}
