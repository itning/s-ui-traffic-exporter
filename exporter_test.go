package main

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

const clientSchema = `CREATE TABLE clients(name text, up integer, down integer, enable numeric, volume integer, expiry integer);`

const statsSchema = `CREATE TABLE stats(date_time integer, resource text, tag text, direction numeric, traffic integer);
    CREATE INDEX idx_stats_date_time ON stats(date_time);
    CREATE UNIQUE INDEX idx_stats_bucket ON stats(resource,tag,date_time,direction);`

func execSQL(t *testing.T, db *sql.DB, query string) {
	t.Helper()
	if _, err := db.Exec(query); err != nil {
		t.Fatal(err)
	}
}

// S-UI stays connected and writing in WAL mode while the exporter reads.
func databases(t *testing.T, schema string) (writer, reader *sql.DB) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "S-UI #1.db")
	writer, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { writer.Close() })
	execSQL(t, writer, "PRAGMA journal_mode=WAL;"+schema)
	reader, err = openDatabase(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { reader.Close() })
	return writer, reader
}

func handler(t *testing.T, db *sql.DB) http.Handler {
	t.Helper()
	reg := prometheus.NewPedanticRegistry()
	reg.MustRegister(&EmailTrafficCollector{db: db})
	h, err := exporterHandler(db, "/metrics", promhttp.HandlerFor(reg, promhttp.HandlerOpts{}))
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func get(t *testing.T, h http.Handler, path string, status int) string {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	if rec.Code != status {
		t.Fatalf("%s: status %d, body %s", path, rec.Code, rec.Body.String())
	}
	return rec.Body.String()
}

func TestReadOnlyAndScrapeHealth(t *testing.T) {
	writer, db := databases(t, clientSchema)
	if _, err := db.Exec("DELETE FROM clients"); err == nil {
		t.Fatal("exporter unexpectedly opened the database for writing")
	}
	h := handler(t, db)
	if empty := get(t, h, "/metrics", 200); !strings.Contains(empty, "sui_scrape_success 1\n") || strings.Contains(empty, "name_traffic_") {
		t.Fatal(empty)
	}
	execSQL(t, writer, `INSERT INTO clients VALUES ('Alice',3,7,1,900,1700000000), ('Bob',2,5,0,0,0);`)
	text := get(t, h, "/metrics", 200)
	for _, line := range []string{
		`name_traffic_upload_bytes_total{enable="true",name="Alice"} 3`,
		`name_traffic_download_bytes_total{enable="false",name="Bob"} 5`,
		`sui_client_quota_bytes{name="Alice"} 900`,
		`sui_client_expiry_timestamp_seconds{name="Alice"} 1.7e+09`,
		`sui_client_quota_bytes{name="Bob"} 0`,
		`sui_client_expiry_timestamp_seconds{name="Bob"} 0`,
		"sui_scrape_success 1",
	} {
		if !strings.Contains(text, line+"\n") {
			t.Fatalf("missing %s in %s", line, text)
		}
	}
	const prefix = "\nsui_last_success_timestamp_seconds "
	_, rest, found := strings.Cut(text, prefix)
	last, _, _ := strings.Cut(rest, "\n")
	if !found || last == "0" {
		t.Fatal(text)
	}
	execSQL(t, writer, "DROP TABLE clients;")
	failed := get(t, h, "/metrics", 200)
	if !strings.Contains(failed, "sui_scrape_success 0\n") || !strings.Contains(failed, prefix+last+"\n") || strings.Contains(failed, "name_traffic_") {
		t.Fatal(failed)
	}
}

func TestLegacySchema(t *testing.T) {
	_, db := databases(t, `CREATE TABLE clients(name text, up integer, down integer, enable numeric);
       INSERT INTO clients VALUES ('legacy', 42, 7, 1);`)
	h := handler(t, db)
	text := get(t, h, "/metrics", http.StatusOK)
	if !strings.Contains(text, `name_traffic_upload_bytes_total{enable="true",name="legacy"} 42`) ||
		!strings.Contains(text, "sui_scrape_success 1") || strings.Contains(text, "sui_client_") {
		t.Fatal(text)
	}
	if msg := get(t, h, "/api/v1/traffic", http.StatusServiceUnavailable); strings.Contains(msg, "SQL") {
		t.Fatal(msg)
	}
}

func readPage(t *testing.T, h http.Handler, query string) trafficPage {
	t.Helper()
	body := get(t, h, "/api/v1/traffic"+query, 200)
	if strings.Contains(body, "protected-value") {
		t.Fatal("leaked user or configuration")
	}
	var page trafficPage
	if err := json.Unmarshal([]byte(body), &page); err != nil {
		t.Fatal(err)
	}
	return page
}

func TestTrafficPage(t *testing.T) {
	writer, db := databases(t, statsSchema+`
        CREATE TABLE inbounds(tag text, type text, options text);
        CREATE TABLE outbounds(tag text, type text);
        INSERT INTO inbounds VALUES ('a','vless','protected-value'),('b','hysteria2','{}');
        INSERT INTO outbounds VALUES ('a','direct');
        INSERT INTO stats VALUES (90,'user','protected-value',1,9000),
          (100,'inbound','a',1,9), (100,'inbound','a',0,16),
          (100,'inbound','b',0,8), (100,'outbound','a',1,5),
          (110,'user','protected-value',1,500),
          (120,'inbound','deleted',1,3), (125,'inbound','a',0,6);`)
	h := handler(t, db)
	first := readPage(t, h, "?limit=1")
	want := trafficPage{Points: []trafficPoint{
		{100, "inbound", "a", "vless", 9, 16},
		{100, "inbound", "b", "hysteria2", 0, 8},
		{100, "outbound", "a", "direct", 5, 0},
	}, NextSince: 120}
	if !reflect.DeepEqual(first, want) {
		t.Fatalf("%+v", first)
	}
	next := readPage(t, h, "?since=120&limit=2")
	if len(next.Points) != 2 || next.NextSince != 0 || next.Points[0] != (trafficPoint{120, "inbound", "deleted", "", 3, 0}) {
		t.Fatalf("%+v", next)
	}
	execSQL(t, writer, "UPDATE stats SET traffic=18 WHERE date_time=125;")
	if current := readPage(t, h, "?since=125"); len(current.Points) != 1 || current.Points[0].Down != 18 {
		t.Fatalf("%+v", current)
	}
	if tail := readPage(t, h, "?since=126"); tail.Points == nil || len(tail.Points) != 0 || tail.NextSince != 0 {
		t.Fatalf("%+v", tail)
	}
}

func TestPageBoundsAndMissingProtocolTables(t *testing.T) {
	writer, db := databases(t, statsSchema+`
        INSERT INTO stats VALUES (1,'inbound','old',0,1);
        WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i<8192)
        INSERT INTO stats SELECT 2,'outbound','tag-'||i,1,i FROM n;`)
	h := handler(t, db)
	page := readPage(t, h, "")
	if len(page.Points) != 1 || page.Points[0].Type != "" || page.NextSince != 2 {
		t.Fatalf("count %d, cursor %d", len(page.Points), page.NextSince)
	}
	execSQL(t, writer, `INSERT INTO stats VALUES (2,'inbound','extra',1,10);`)
	get(t, h, "/api/v1/traffic?since=2", http.StatusUnprocessableEntity)
	for _, q := range []string{"?since=-1", "?limit=0", "?limit=1441", "?limit=abc", "?since=", "?since=2&since=3"} {
		get(t, h, "/api/v1/traffic"+q, http.StatusBadRequest)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/traffic", nil))
	if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != "GET" {
		t.Fatalf("POST status: %d", rec.Code)
	}
}
