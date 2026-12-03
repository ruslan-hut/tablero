// Package config reads config.yml (cleanenv): YAML file, then environment variables over it.
// Secrets come only from the file or the environment, never from flags.
package config

import (
	"errors"
	"regexp"
	"time"

	"github.com/ilyakaznacheev/cleanenv"
)

// Config is the server configuration.
type Config struct {
	Listen    string `yaml:"listen" env:"TABLERO_LISTEN" env-default:":8080"`
	PublicURL string `yaml:"public_url" env:"TABLERO_PUBLIC_URL" env-default:"http://localhost:8080"`
	Telegram  string `yaml:"telegram" env:"TABLERO_TELEGRAM"`
	DataDir   string `yaml:"data_dir" env:"TABLERO_DATA_DIR" env-default:"data"`
	// HSTS sends Strict-Transport-Security: only behind TLS (production).
	HSTS    bool `yaml:"hsts" env:"TABLERO_HSTS"`
	Content struct {
		Dir    string `yaml:"dir" env:"TABLERO_CONTENT_DIR" env-default:"../tablero-content"`
		Remote string `yaml:"remote" env:"TABLERO_CONTENT_REMOTE" env-default:"origin"`
		Branch string `yaml:"branch" env:"TABLERO_CONTENT_BRANCH" env-default:"main"`
		Push   bool   `yaml:"push" env:"TABLERO_CONTENT_PUSH" env-default:"true"`
		Drafts bool   `yaml:"drafts" env:"TABLERO_DRAFTS"`
	} `yaml:"content"`
	Auth struct {
		JWTSecret  string        `yaml:"jwt_secret" env:"TABLERO_JWT_SECRET"`
		AccessTTL  time.Duration `yaml:"access_ttl" env:"TABLERO_ACCESS_TTL" env-default:"1h"`
		RefreshTTL time.Duration `yaml:"refresh_ttl" env:"TABLERO_REFRESH_TTL" env-default:"720h"`
	} `yaml:"auth"`
	// Mail is how the site sends letters (account confirmation, password reset). Without
	// smtp.host letters are written as .eml files to dir (local runs).
	Mail struct {
		From string `yaml:"from" env:"TABLERO_MAIL_FROM" env-default:"programmer.com.ua <noreply@localhost>"`
		Dir  string `yaml:"dir" env:"TABLERO_MAIL_DIR"`
		SMTP struct {
			Host     string `yaml:"host" env:"TABLERO_SMTP_HOST"`
			Port     int    `yaml:"port" env:"TABLERO_SMTP_PORT" env-default:"587"`
			User     string `yaml:"user" env:"TABLERO_SMTP_USER"`
			Password string `yaml:"password" env:"TABLERO_SMTP_PASSWORD"`
			// TLS is starttls (default), tls (implicit, 465) or none (mailpit).
			TLS string `yaml:"tls" env:"TABLERO_SMTP_TLS" env-default:"starttls"`
		} `yaml:"smtp"`
	} `yaml:"mail"`
	// TrustProxy takes the client address from X-Forwarded-For for rate limits, only on
	// connections from 127.0.0.1/::1 (the local nginx).
	TrustProxy bool `yaml:"trust_proxy" env:"TABLERO_TRUST_PROXY"`
	Limits     struct {
		MediaBytes int64 `yaml:"media_bytes" env:"TABLERO_MEDIA_BYTES" env-default:"5242880"`
		FileBytes  int64 `yaml:"file_bytes" env:"TABLERO_FILE_BYTES" env-default:"52428800"`
	} `yaml:"limits"`
	// Analytics is Google Analytics 4 behind a consent banner and the Search Console verification;
	// empty values leave them out (staging).
	Analytics struct {
		GA4ID           string `yaml:"ga4_id" env:"TABLERO_GA4_ID"`
		GSCVerification string `yaml:"gsc_verification" env:"TABLERO_GSC_VERIFICATION"`
	} `yaml:"analytics"`
}

var (
	ga4Re = regexp.MustCompile(`^G-[A-Z0-9]{4,20}$`)
	gscRe = regexp.MustCompile(`^[A-Za-z0-9_-]{10,100}$`)
)

// MCPEnabled reports whether /mcp and /oauth are served: only with a JWT secret.
func (c *Config) MCPEnabled() bool { return c.Auth.JWTSecret != "" }

// Load reads path (empty: environment and defaults only).
func Load(path string) (*Config, error) {
	var c Config
	var err error
	if path == "" {
		err = cleanenv.ReadEnv(&c)
	} else {
		err = cleanenv.ReadConfig(path, &c)
	}
	if err != nil {
		return nil, err
	}
	switch c.Mail.SMTP.TLS {
	case "starttls", "tls", "none":
	default:
		return nil, errors.New("mail.smtp.tls: starttls, tls or none")
	}
	if c.Auth.JWTSecret != "" && len(c.Auth.JWTSecret) < 32 {
		return nil, errors.New("auth.jwt_secret is shorter than 32 characters (openssl rand -hex 32)")
	}
	if id := c.Analytics.GA4ID; id != "" && !ga4Re.MatchString(id) {
		return nil, errors.New("analytics.ga4_id: G-XXXXXXXXXX, the Measurement ID of the GA4 stream")
	}
	if v := c.Analytics.GSCVerification; v != "" && !gscRe.MatchString(v) {
		return nil, errors.New("analytics.gsc_verification: the content of the google-site-verification meta tag")
	}
	return &c, nil
}
