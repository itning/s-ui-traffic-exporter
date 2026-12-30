package main

import (
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/exporter-toolkit/web"
	"golang.org/x/crypto/bcrypt"
)

// Exercise the same authenticated TLS listener as production with the
// standard library's local test certificate and an isolated SQLite database.
func TestExporterHTTPS(t *testing.T) {
	_, db := databases(t, clientSchema+statsSchema+
		`INSERT INTO stats VALUES(315,'inbound','test',1,250);`)
	template := httptest.NewTLSServer(http.NotFoundHandler())
	cert := template.TLS.Certificates[0]
	client := template.Client()
	client.Timeout = 5 * time.Second
	template.Close()
	key, err := x509.MarshalPKCS8PrivateKey(cert.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	write := func(name string, data []byte) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	write("cert.pem", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Certificate[0]}))
	write("key.pem", pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key}))
	hash, err := bcrypt.GenerateFromPassword([]byte("local-test"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	config := write("web.yml", fmt.Appendf(nil, `tls_server_config:
  cert_file: cert.pem
  key_file: key.pem
basic_auth_users:
  reader: %s
`, hash))
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: handler(t, db)}
	done := make(chan error, 1)
	go func() {
		done <- web.Serve(l, srv, &web.FlagConfig{WebConfigFile: &config}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	}()
	defer func() {
		srv.Close()
		l.Close()
		if err := <-done; !errors.Is(err, http.ErrServerClosed) {
			t.Error(err)
		}
	}()
	for _, tc := range []struct{ path, want string }{
		{"/metrics", "sui_scrape_success 1"},
		{"/api/v1/traffic", "\"tag\":\"test\""},
	} {
		for _, authorized := range []bool{false, true} {
			req, err := http.NewRequest("GET", "https://"+l.Addr().String()+tc.path, nil)
			if err != nil {
				t.Fatal(err)
			}
			if authorized {
				req.SetBasicAuth("reader", "local-test")
			}
			response, err := client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			body, err := io.ReadAll(response.Body)
			response.Body.Close()
			if err != nil {
				t.Fatal(err)
			}
			status := http.StatusUnauthorized
			if authorized {
				status = http.StatusOK
			}
			if response.StatusCode != status || strings.Contains(string(body), tc.want) != authorized {
				t.Fatalf("path %s, authorized %v, status %d, response %s", tc.path, authorized, response.StatusCode, body)
			}
		}
	}
}
