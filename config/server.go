package config

import "time"

// ServerList is server.yml. Add sibling blocks (JWT, storage, ...) here as features need them.
type ServerList struct {
	Rest Server
}

// Server is the HTTP listener (server.rest.*). Env override example: SERVER_REST_PORT=9090.
type Server struct {
	Name            string        `mapstructure:"name"`
	Env             string        `mapstructure:"env"` // development | staging | production
	Host            string        `mapstructure:"host"`
	Port            int           `mapstructure:"port"`
	ReadTimeout     time.Duration `mapstructure:"readTimeout"`
	WriteTimeout    time.Duration `mapstructure:"writeTimeout"`
	IdleTimeout     time.Duration `mapstructure:"idleTimeout"`
	ShutdownTimeout time.Duration `mapstructure:"shutdownTimeout"`
	BodyLimitBytes  int           `mapstructure:"bodyLimitBytes"`
	// CorsOrigins is the browser allowlist. Env: SERVER_REST_CORSORIGINS=url1,url2. Never "*".
	CorsOrigins []string `mapstructure:"corsOrigins"`
	// ProxyHeader / TrustedProxies tell the server which reverse proxies may set the client address
	// (for example X-Forwarded-For from the load balancer). Without them the client address is the
	// TCP peer, which behind a load balancer is the balancer itself, so the platform IP allowlist and
	// the per-IP rate limits would all see one address. Only addresses in TrustedProxies are believed.
	ProxyHeader    string   `mapstructure:"proxyHeader"`
	TrustedProxies []string `mapstructure:"trustedProxies"`
}

// IsProduction reports whether the app runs in production.
func (s Server) IsProduction() bool { return s.Env == "production" }
