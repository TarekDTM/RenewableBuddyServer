package main

import (
	"context"
	"database/sql"
	"errors"
	"expvar"
	"flag"
	"fmt"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
	_ "time/tzdata" // the distroless image has no zoneinfo; savings use IANA zones

	"github.com/TarekDTM/RenewableBuddyServer/internal/data"
	"github.com/TarekDTM/RenewableBuddyServer/internal/jsonlogger"
	"github.com/TarekDTM/RenewableBuddyServer/internal/mailer"
	"github.com/TarekDTM/RenewableBuddyServer/internal/pvgis"

	_ "github.com/lib/pq"
)

var (
	buildTime string
	version   string
)

// Application config
type config struct {
	port int
	env  string
	db   struct {
		dsn          string
		maxOpenConns int
		maxIdleConns int
		maxIdleTime  string
	}
	cors struct {
		trustedOrigins []string
	}
	// trustedProxies are the reverse proxies whose X-Forwarded-For we believe.
	trustedProxies trustedProxies
	// frontendURL is where links in emails point (activation, password reset).
	frontendURL string
	// cookieSecure marks the session cookie Secure (HTTPS only). Off in
	// development, where the API runs on plain http://localhost.
	cookieSecure bool
	// pvgisURL is the PVGIS API used for expected solar output.
	pvgisURL string
	limiter  struct {
		rps     float64
		burst   int
		enabled bool
	}
	smtp struct {
		host     string
		port     int
		username string
		password string
		sender   string
	}
}

// Application main source
type application struct {
	config config
	logger *jsonlogger.Logger
	models data.Models
	mailer mailer.Mailer
	pvgis  *pvgis.Client
	wg     sync.WaitGroup
}

// envString returns the environment variable, or def when it is unset.
func envString(key, def string) string {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		return v
	}
	return def
}

// envInt returns the environment variable as an int, or def.
func envInt(key string, def int) int {
	if v, err := strconv.Atoi(os.Getenv(key)); err == nil {
		return v
	}
	return def
}

func main() {
	// Every flag can also come from an environment variable (flags win).
	// That lets the container image be configured without a shell.
	var cfg config
	flag.IntVar(&cfg.port, "port", envInt("PORT", 4000), "API server port (env PORT)")
	flag.StringVar(&cfg.env, "env", envString("APP_ENV", "development"), "Environment (development|staging|production) (env APP_ENV)")
	flag.StringVar(&cfg.db.dsn, "db-dsn", os.Getenv("RENEWABLE_BUDDY_DB_DSN"), "PostgreSQL DSN (env RENEWABLE_BUDDY_DB_DSN)")

	flag.IntVar(&cfg.db.maxOpenConns, "db-max-open-conns", 25, "PostgreSQL max open connections")
	flag.IntVar(&cfg.db.maxIdleConns, "db-max-idle-conns", 25, "PostgreSQL max idle connections")
	flag.StringVar(&cfg.db.maxIdleTime, "db-max-idle-time", "15m", "PostgreSQL max connection idle time")

	// The dashboard fires several requests at once, so allow a burst.
	flag.Float64Var(&cfg.limiter.rps, "limiter-rps", 10, "Rate limiter maximum requests per second per IP")
	flag.IntVar(&cfg.limiter.burst, "limiter-burst", 40, "Rate limiter maximum burst per IP (a project page makes about 10 requests at once)")
	flag.BoolVar(&cfg.limiter.enabled, "limiter-enabled", true, "enable rate limiter")

	flag.StringVar(&cfg.smtp.host, "smtp-host", envString("SMTP_HOST", "smtp.mailtrap.io"), "SMTP host (env SMTP_HOST)")
	flag.IntVar(&cfg.smtp.port, "smtp-port", envInt("SMTP_PORT", 25), "SMTP port (env SMTP_PORT)")
	flag.StringVar(&cfg.smtp.username, "smtp-username", os.Getenv("SMTP_USER_NAME"), "SMTP username (env SMTP_USER_NAME)")
	flag.StringVar(&cfg.smtp.password, "smtp-password", os.Getenv("SMTP_PASSWORD"), "SMTP password (env SMTP_PASSWORD)")
	flag.StringVar(&cfg.smtp.sender, "smtp-sender", envString("SMTP_SENDER", "Renewable Buddy <no-reply@renewablebuddy.local>"), "SMTP sender (env SMTP_SENDER)")

	flag.StringVar(&cfg.frontendURL, "frontend-url", envString("FRONTEND_URL", "http://localhost:3000"), "Web app base URL used in email links (env FRONTEND_URL)")

	flag.BoolVar(&cfg.cookieSecure, "cookie-secure", envString("COOKIE_SECURE", "") != "false" && envString("APP_ENV", "development") != "development",
		"mark the session cookie Secure, HTTPS only (default: on except in development) (env COOKIE_SECURE=false to turn off)")
	flag.StringVar(&cfg.pvgisURL, "pvgis-url", envString("PVGIS_URL", pvgis.DefaultBaseURL), "PVGIS API base URL (env PVGIS_URL)")

	cfg.cors.trustedOrigins = strings.Fields(os.Getenv("TRUSTED_CORS_ORIGINS"))
	flag.Func("cors-trusted-origins", "Trusted CORS origins, space separated (env TRUSTED_CORS_ORIGINS)", func(val string) error {
		cfg.cors.trustedOrigins = strings.Fields(val)
		return nil
	})
	var err error
	if cfg.trustedProxies, err = parseTrustedProxies(os.Getenv("TRUSTED_PROXIES")); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	flag.Func("trusted-proxies", "Reverse proxies (IPs or CIDR ranges) whose X-Forwarded-For is believed, space or comma separated (env TRUSTED_PROXIES)", func(val string) error {
		p, err := parseTrustedProxies(val)
		cfg.trustedProxies = p
		return err
	})
	displayVersion := flag.Bool("version", false, "Display version and exit")

	flag.Parse()
	if *displayVersion {
		fmt.Printf("Version:\t%s\n", version)
		fmt.Printf("Build time:\t%s\n", buildTime)

		os.Exit(0)
	}
	// Initialize logger
	logger := jsonlogger.New(os.Stdout, jsonlogger.LevelInfo)
	cfg.frontendURL = strings.TrimRight(cfg.frontendURL, "/")
	if cfg.db.dsn == "" {
		logger.PrintFatal(errors.New("no database DSN: set -db-dsn or RENEWABLE_BUDDY_DB_DSN"), nil)
	}

	// Init DB
	db, err := openDP(cfg)
	if err != nil {
		logger.PrintFatal(err, nil)
	}
	defer db.Close()
	logger.PrintInfo("Database connection pool established", nil)

	// Metrics
	expvar.NewString("version").Set(version)
	expvar.Publish("goroutines", expvar.Func(func() interface{} {
		return runtime.NumGoroutine()
	}))
	expvar.Publish("database", expvar.Func(func() interface{} {
		return db.Stats()
	}))
	expvar.Publish("timestamp", expvar.Func(func() interface{} {
		return time.Now().Unix()
	}))
	//Initialize application with config and logger
	app := &application{
		config: cfg,
		logger: logger,
		models: data.NewModels(db),
		mailer: mailer.New(cfg.smtp.host, cfg.smtp.port, cfg.smtp.username, cfg.smtp.password, cfg.smtp.sender),
		pvgis:  pvgis.New(cfg.pvgisURL),
	}
	err = app.serve()
	if err != nil {
		logger.PrintFatal(err, nil)
	}
}
func openDP(cfg config) (*sql.DB, error) {
	db, err := sql.Open("postgres", cfg.db.dsn)

	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(cfg.db.maxOpenConns)
	db.SetMaxIdleConns(cfg.db.maxIdleConns)

	duration, err := time.ParseDuration(cfg.db.maxIdleTime)
	if err != nil {
		return nil, err
	}
	db.SetConnMaxIdleTime(duration)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)

	defer cancel()
	err = db.PingContext(ctx)
	if err != nil {
		return nil, err
	}
	return db, nil
}
