package main

import (
	"bytes"
	"database/sql"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/alecthomas/kingpin/v2"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/prometheus/common/promslog"
	"github.com/prometheus/common/promslog/flag"
	"github.com/prometheus/common/version"
	"github.com/prometheus/exporter-toolkit/web"
	"github.com/prometheus/exporter-toolkit/web/kingpinflag"
	_ "modernc.org/sqlite"
)

// Read live WAL updates while keeping the S-UI database read-only on every connection.
func openDatabase(path string) (*sql.DB, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	path = filepath.ToSlash(abs)
	if !strings.HasPrefix(path, "/") { // Drive letter on Windows.
		path = "/" + path
	}
	dsn := url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro&_pragma=query_only(1)&_pragma=busy_timeout(500)"}
	db, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(4)
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

func IsSQLiteFile(filePath string) (bool, error) {
	signature := []byte("SQLite format 3\x00")
	buf := make([]byte, len(signature))
	file, err := os.Open(filePath)
	if err != nil {
		return false, err
	}
	defer file.Close()
	_, err = file.ReadAt(buf, 0)
	if err != nil {
		return false, err
	}
	return bytes.Equal(buf, signature), nil
}

func main() {
	var (
		metricsPath  = kingpin.Flag("web.telemetry-path", "Path under which to expose metrics.").Default("/metrics").String()
		maxProcs     = kingpin.Flag("runtime.gomaxprocs", "The target number of CPUs Go will run on (GOMAXPROCS)").Envar("GOMAXPROCS").Default("1").Int()
		dbPath       = kingpin.Flag("db-path", "Path to the SQLite database").Default("/usr/local/s-ui/db/s-ui.db").String()
		toolkitFlags = kingpinflag.AddFlags(kingpin.CommandLine, ":9100")
	)

	promslogConfig := &promslog.Config{}
	flag.AddFlags(kingpin.CommandLine, promslogConfig)
	kingpin.Version(version.Print("s-ui-traffic-exporter"))
	kingpin.CommandLine.UsageWriter(os.Stdout)
	kingpin.HelpFlag.Short('h')
	kingpin.Parse()
	logger := promslog.New(promslogConfig)

	logger.Info("Starting s-ui-traffic-exporter", "version", version.Info())
	logger.Info("Build context", "build_context", version.BuildContext())

	isSQLite, err := IsSQLiteFile(*dbPath)
	if err != nil {
		logger.Error("Failed to check SQLite file", "error", err)
		return
	}
	if !isSQLite {
		logger.Error("Not a valid SQLite file", "path", *dbPath)
		return
	}

	db, err := openDatabase(*dbPath)
	if err != nil {
		logger.Error("Failed to open database", "error", err)
		return
	}
	defer db.Close()

	runtime.GOMAXPROCS(*maxProcs)
	logger.Debug("Go MAXPROCS", "procs", runtime.GOMAXPROCS(0))

	collector := &EmailTrafficCollector{db: db}
	prometheus.MustRegister(collector)

	mux, err := exporterHandler(db, *metricsPath, promhttp.Handler())
	if err != nil {
		logger.Error("Failed to create HTTP handler", "error", err)
		os.Exit(1)
	}
	server := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	if err := web.ListenAndServe(server, toolkitFlags, logger); err != nil {
		logger.Error("Server failed to start", "error", err)
		os.Exit(1)
	}
}

func exporterHandler(db *sql.DB, metricsPath string, metrics http.Handler) (http.Handler, error) {
	const trafficPath = "/api/v1/traffic"
	if metricsPath == trafficPath {
		return nil, errors.New("metrics path conflicts with the traffic API")
	}
	mux := http.NewServeMux()
	mux.Handle(metricsPath, metrics)
	mux.Handle(trafficPath, trafficHandler{db: db})
	if metricsPath != "/" {
		landingConfig := web.LandingConfig{
			Name:        "s-ui Traffic Exporter",
			Description: "Exports name traffic statistics from s-ui SQLite DB",
			Version:     version.Info(),
			Links: []web.LandingLinks{
				{
					Address: metricsPath,
					Text:    "Metrics",
				},
			},
		}
		landingPage, err := web.NewLandingPage(landingConfig)
		if err != nil {
			return nil, err
		}
		mux.Handle("/", landingPage)
	}

	return mux, nil
}
