package services

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"kiltro/internal/config"
	"kiltro/internal/procutil"
)

func makeZip(t *testing.T, names ...string) []byte {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	for _, n := range names {
		f, err := w.Create(n)
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprint(f, ";extension=curl\n")
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestInstallPHP(t *testing.T) {
	root := t.TempDir()
	t.Setenv(config.EnvRoot, root)
	phpDir := filepath.Join(root, "bin", "php")
	current := "php-8.4.1-nts-Win32-vs17-x64"
	if err := os.MkdirAll(filepath.Join(phpDir, current), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"php-cgi.exe", "php.exe", "php.ini"} {
		if err := os.WriteFile(filepath.Join(phpDir, current, f), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	good := makeZip(t, "php-cgi.exe", "php.exe", "php.ini-development", "ext/php_curl.dll")
	evil := makeZip(t, "../../fuera.txt")
	sum := func(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }
	name := func(v string) string { return "php-" + v + "-nts-Win32-vs17-x64" }
	slow := make(chan struct{})
	mux := http.NewServeMux()
	mux.HandleFunc("/releases.json", func(w http.ResponseWriter, _ *http.Request) {
		e := func(v, sha string) string {
			return fmt.Sprintf(`"%s":{"version":"%s","nts-vs17-x64":{"mtime":"x","zip":{"path":"%s.zip","size":"1MB","sha256":"%s"}},"ts-vs17-x64":{"zip":{"path":"x"}}}`, v, v, name(v), sha)
		}
		fmt.Fprintf(w, "{%s,%s,%s,%s,%s}", e("8.9.1", sum(good)), e("8.10.2", sum(good)), e("8.6.0", sum(evil)), e("8.7.0", sum(good)),
			`"9.0":{"nts-vs17-x64":{"zip":{"path":"..\\..\\malo.zip","size":"1","sha256":"`+sum(good)+`"}}}`)
	})
	serve := func(v string, b []byte) {
		mux.HandleFunc("/"+name(v)+".zip", func(w http.ResponseWriter, _ *http.Request) { w.Write(b) })
	}
	serve("8.9.1", good)
	serve("8.6.0", evil)
	serve("8.7.0", append([]byte("alterado"), good...))
	mux.HandleFunc("/"+name("8.10.2")+".zip", func(w http.ResponseWriter, r *http.Request) {
		w.Write(good[:10])
		w.(http.Flusher).Flush()
		close(slow)
		<-r.Context().Done()
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	oldURL, oldCheck := phpReleasesURL, checkPHPRuns
	phpReleasesURL, checkPHPRuns = srv.URL+"/", func(*procutil.Job, string) error { return nil }
	defer func() { phpReleasesURL, checkPHPRuns = oldURL, oldCheck }()

	list, err := PHPReleases(context.Background())
	if err != nil || len(list) != 4 {
		t.Fatalf("lista: %+v %v", list, err)
	}
	if list[0].Version != "8.10.2" { // orden numérico, no alfabético
		t.Errorf("la primera debería ser 8.10.2: %+v", list)
	}

	m, err := NewManager(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	nothing := func() {}

	// Checksum que no coincide y zip con rutas hacia afuera: no se instala nada.
	for _, v := range []string{"8.7.0", "8.6.0", "1.2.3"} {
		if err := m.InstallPHP(name(v), nothing); err == nil {
			t.Errorf("%s no debería instalarse", v)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "fuera.txt")); err == nil {
		t.Error("el zip escribió fuera de su carpeta")
	}

	// Cancelar, y que no se puedan hacer dos a la vez.
	go func() {
		<-slow
		if err := m.InstallPHP(name("8.9.1"), nothing); err == nil {
			t.Error("no debería dejar dos descargas a la vez")
		}
		m.CancelPHPDownload()
	}()
	done := make(chan error, 1)
	go func() { done <- m.InstallPHP(name("8.10.2"), nothing) }()
	select {
	case err := <-done:
		if err == nil {
			t.Error("la descarga cancelada no debería instalarse")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("cancelar no cortó la descarga")
	}

	// Sin restos y sin haber cambiado nada.
	if left, _ := os.ReadDir(phpDir); len(left) != 1 {
		t.Errorf("quedaron restos: %v", left)
	}

	if err := m.InstallPHP(name("8.9.1"), nothing); err != nil {
		t.Fatal(err)
	}
	if ini, _ := os.ReadFile(filepath.Join(phpDir, name("8.9.1"), "php.ini")); !bytes.Contains(ini, []byte("\nextension=curl")) {
		t.Errorf("php.ini sin las extensiones por defecto:\n%s", ini)
	}
	// La 8.9.1 es más nueva, pero se sigue usando la que estaba.
	if got := config.Current().PHP; got != current {
		t.Errorf("la versión en uso cambió a %q", got)
	}

	if err := m.RemovePHP(current); err == nil {
		t.Error("no se debe poder borrar la versión elegida")
	}
	if err := m.RemovePHP(".."); err == nil {
		t.Error("solo se borran versiones instaladas")
	}
	if err := m.RemovePHP(name("8.9.1")); err != nil {
		t.Fatal(err)
	}
	if left, _ := os.ReadDir(phpDir); len(left) != 1 || left[0].Name() != current {
		t.Errorf("tras borrar: %v", left)
	}
}
