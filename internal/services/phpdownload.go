package services

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"kiltro/internal/config"
	"kiltro/internal/i18n"
	"kiltro/internal/procutil"
)

// Descargador de versiones de PHP.
//
// La lista es la oficial de PHP para Windows (releases.json): trae la última
// versión de cada rama (7.4, 8.0, 8.1...) con su SHA-256. Los pasos son:
//
//  1. Descargar el zip a una carpeta temporal dentro de bin/php/.
//  2. Comparar el SHA-256: si no coincide, no se instala nada.
//  3. Descomprimir y comprobar que ese php.exe arranca en esta PC.
//  4. Recién ahí, renombrar la carpeta a su nombre final. Así nunca queda una
//     versión a medias en el desplegable, aunque se corte la luz.

// phpReleasesURL es variable solo para que los tests usen un servidor local.
var phpReleasesURL = "https://downloads.php.net/~windows/releases/"

const (
	phpTempPrefix  = ".descarga-" // no calza con "php-*": no se ve como una versión
	phpMaxZipBytes = 300 << 20    // un zip de PHP pesa ~35 MB; esto es solo un tope de seguridad
)

// Nombre de los zip que se aceptan: NTS (la indicada para FastCGI) y x64. El
// nombre viene de internet y termina siendo una carpeta: por eso es tan estricto.
var phpZipRe = regexp.MustCompile(`^(php-\d+\.\d+\.\d+(?:-\d+)?-nts-Win32-v[cs]\d+-x64)\.zip$`)

// PHPRelease es una versión que se puede descargar. Se envía a la UI.
type PHPRelease struct {
	Name      string `json:"name"`      // nombre de la carpeta en bin/php/
	Version   string `json:"version"`   // ej. "8.3.38"
	Size      string `json:"size"`      // ej. "32.65MB"
	Installed bool   `json:"installed"` // ya está en bin/php/
	sha256    string
}

// PHPDownload es el estado de la descarga en curso, para la UI.
type PHPDownload struct {
	Name     string `json:"name"`     // "" = no hay ninguna
	Received int64  `json:"received"` // bytes
	Total    int64  `json:"total"`    // 0 = desconocido
	Step     string `json:"step"`     // "download" o "install"
}

// phpDownloader guarda la descarga en curso (una a la vez).
type phpDownloader struct {
	mu     sync.Mutex
	state  PHPDownload
	cancel context.CancelFunc
}

// Sin tope para toda la descarga (la conexión puede ser lenta y hay botón para
// cancelar), pero sí para que el servidor empiece a responder.
var phpHTTP = &http.Client{Transport: &http.Transport{
	Proxy:                 http.ProxyFromEnvironment,
	ResponseHeaderTimeout: 20 * time.Second,
}}

func phpGet(ctx context.Context, url string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Kiltro")
	res, err := phpHTTP.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK {
		res.Body.Close()
		return nil, fmt.Errorf("HTTP %d (%s)", res.StatusCode, url)
	}
	return res, nil
}

// PHPReleases pide la lista oficial, de la versión más nueva a la más vieja.
func PHPReleases(ctx context.Context) ([]PHPRelease, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	res, err := phpGet(ctx, phpReleasesURL+"releases.json")
	if err != nil {
		return nil, i18n.Wrap(err, "phpdl.listFailed")
	}
	defer res.Body.Close()

	// { "8.3": { "version": "8.3.38", "nts-vs16-x64": { "zip": {path, size, sha256} }, ... } }
	var branches map[string]map[string]json.RawMessage
	if err := json.NewDecoder(io.LimitReader(res.Body, 5<<20)).Decode(&branches); err != nil {
		return nil, i18n.Wrap(err, "phpdl.listFailed")
	}
	var list []PHPRelease
	for _, builds := range branches {
		for key, raw := range builds {
			if !strings.HasPrefix(key, "nts-") || !strings.HasSuffix(key, "-x64") {
				continue
			}
			var build struct {
				Zip struct{ Path, Size, SHA256 string }
			}
			if json.Unmarshal(raw, &build) != nil {
				continue
			}
			m := phpZipRe.FindStringSubmatch(build.Zip.Path)
			if m == nil || len(build.Zip.SHA256) != 64 {
				continue // sin checksum no se ofrece
			}
			p, _ := phpVersionParts(m[1])
			_, statErr := os.Stat(config.Path("bin", "php", m[1], "php-cgi.exe"))
			list = append(list, PHPRelease{
				Name: m[1], Version: fmt.Sprintf("%d.%d.%d", p[0], p[1], p[2]),
				Size: build.Zip.Size, Installed: statErr == nil, sha256: strings.ToLower(build.Zip.SHA256),
			})
		}
	}
	sort.Slice(list, func(i, j int) bool {
		a, _ := phpVersionParts(list[i].Name)
		b, _ := phpVersionParts(list[j].Name)
		for k := range a {
			if a[k] != b[k] {
				return a[k] > b[k]
			}
		}
		return list[i].Name > list[j].Name
	})
	return list, nil
}

// PHPDownloadState devuelve la descarga en curso (Name vacío si no hay).
func (m *ServiceManager) PHPDownloadState() PHPDownload {
	m.phpDL.mu.Lock()
	defer m.phpDL.mu.Unlock()
	return m.phpDL.state
}

// CancelPHPDownload corta la descarga en curso (si hay).
func (m *ServiceManager) CancelPHPDownload() {
	m.phpDL.mu.Lock()
	defer m.phpDL.mu.Unlock()
	if m.phpDL.cancel != nil {
		m.phpDL.cancel()
	}
}

func (m *ServiceManager) setPHPDownload(change func(*PHPDownload), onProgress func()) {
	m.phpDL.mu.Lock()
	change(&m.phpDL.state)
	m.phpDL.mu.Unlock()
	onProgress()
}

// InstallPHP descarga e instala una versión de la lista oficial. Vuelve cuando
// terminó (o falló). onProgress se llama cada vez que cambia PHPDownloadState.
// No cambia la versión en uso.
func (m *ServiceManager) InstallPHP(name string, onProgress func()) (err error) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	m.phpDL.mu.Lock()
	if m.phpDL.cancel != nil {
		m.phpDL.mu.Unlock()
		return i18n.Err("phpdl.busy")
	}
	m.phpDL.cancel = cancel
	m.phpDL.state = PHPDownload{Name: name, Step: "download"}
	m.phpDL.mu.Unlock()
	onProgress()

	defer func() {
		if ctx.Err() != nil && err != nil {
			err = i18n.Err("phpdl.cancelled")
		}
		if err != nil {
			m.env.Log.Printf("[php] no se instaló %s: %v", name, err)
		}
		m.phpDL.mu.Lock()
		m.phpDL.cancel = nil
		m.phpDL.state = PHPDownload{}
		m.phpDL.mu.Unlock()
		onProgress()
	}()

	// La lista se pide de nuevo: el checksum sale siempre de la fuente oficial,
	// nunca de la UI.
	list, err := PHPReleases(ctx)
	if err != nil {
		return err
	}
	var rel PHPRelease
	for _, r := range list {
		if r.Name == name {
			rel = r
		}
	}
	if rel.Name == "" {
		return i18n.Err("phpdl.notInList", "name", name)
	}
	final := config.Path("bin", "php", rel.Name)
	if _, err := os.Stat(final); err == nil {
		return i18n.Err("phpdl.exists", "path", final)
	}

	m.env.Log.Printf("[php] descargando %s (%s)", rel.Name, rel.Size)
	if err := os.MkdirAll(config.Path("bin", "php"), 0o755); err != nil {
		return err
	}
	cleanPHPTemp() // restos de una descarga cortada
	tmp, err := os.MkdirTemp(config.Path("bin", "php"), phpTempPrefix)
	if err != nil {
		return i18n.Wrap(err, "err.create", "path", config.Path("bin", "php"))
	}
	defer os.RemoveAll(tmp)

	zipFile := filepath.Join(tmp, "php.zip")
	err = m.downloadFile(ctx, phpReleasesURL+rel.Name+".zip", zipFile, rel.sha256, onProgress)
	if err != nil {
		return err
	}

	m.setPHPDownload(func(d *PHPDownload) { d.Step = "install" }, onProgress)
	dir := filepath.Join(tmp, rel.Name)
	if err := unzip(ctx, zipFile, dir); err != nil {
		return i18n.Wrap(err, "phpdl.unzipFailed")
	}
	if err := checkPHPRuns(m.env.Job, dir); err != nil {
		return err
	}
	if _, err := ensurePhpIni(dir); err != nil {
		return err
	}

	// A partir de aquí ya no se cancela. opMu: que nadie cambie de versión en medio.
	m.opMu.Lock()
	defer m.opMu.Unlock()
	if err := pinCurrentPHP(); err != nil {
		return err
	}
	if err := os.Rename(dir, final); err != nil {
		return i18n.Wrap(err, "err.create", "path", final)
	}
	m.env.Log.Printf("[php] instalado %s", rel.Name)
	return nil
}

// pinCurrentPHP guarda en config.json la versión en uso si el usuario nunca
// eligió una. Sin elección, Kiltro usa la más nueva: al instalar otra, los
// proyectos cambiarían de versión sin que nadie lo pidiera.
func pinCurrentPHP() error {
	if config.Current().PHP != "" {
		return nil
	}
	v, _, err := selectedPHP(listPHPVersions())
	if err != nil {
		return nil // todavía no hay ninguna: la que se instala será la elegida
	}
	return savePHPVersion(v.Name)
}

// downloadFile guarda url en path y verifica su SHA-256 mientras descarga.
func (m *ServiceManager) downloadFile(ctx context.Context, url, path, wantSHA string, onProgress func()) error {
	res, err := phpGet(ctx, url)
	if err != nil {
		return i18n.Wrap(err, "phpdl.failed")
	}
	defer res.Body.Close()
	m.setPHPDownload(func(d *PHPDownload) { d.Total = max(res.ContentLength, 0) }, onProgress)

	f, err := os.Create(path)
	if err != nil {
		return i18n.Wrap(err, "err.create", "path", path)
	}
	defer f.Close()

	hash := sha256.New()
	out := io.MultiWriter(f, hash)
	buf := make([]byte, 256<<10)
	var received int64
	lastNotice := time.Now()
	for {
		n, readErr := res.Body.Read(buf)
		if n > 0 {
			if _, err := out.Write(buf[:n]); err != nil {
				return i18n.Wrap(err, "err.write", "path", path)
			}
			if received += int64(n); received > phpMaxZipBytes {
				return i18n.Err("phpdl.badChecksum")
			}
			// A la UI, como mucho 5 avisos por segundo.
			if time.Since(lastNotice) > 200*time.Millisecond {
				lastNotice = time.Now()
				m.setPHPDownload(func(d *PHPDownload) { d.Received = received }, onProgress)
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return i18n.Wrap(readErr, "phpdl.failed")
		}
	}
	if hex.EncodeToString(hash.Sum(nil)) != wantSHA {
		return i18n.Err("phpdl.badChecksum")
	}
	return f.Close()
}

// unzip descomprime file en dir.
func unzip(ctx context.Context, file, dir string) error {
	r, err := zip.OpenReader(file)
	if err != nil {
		return err
	}
	defer r.Close()
	for _, e := range r.File {
		if err := ctx.Err(); err != nil {
			return err
		}
		// Un zip puede traer rutas como "..\..\algo": nunca escribir fuera de dir.
		name := filepath.FromSlash(e.Name)
		if !filepath.IsLocal(name) {
			return fmt.Errorf("ruta no válida en el zip: %q", e.Name)
		}
		dest := filepath.Join(dir, name)
		if e.FileInfo().IsDir() {
			if err := os.MkdirAll(dest, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			return err
		}
		if err := unzipFile(e, dest); err != nil {
			return err
		}
	}
	return nil
}

func unzipFile(e *zip.File, dest string) error {
	src, err := e.Open()
	if err != nil {
		return err
	}
	defer src.Close()
	out, err := os.Create(dest)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, src); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// checkPHPRuns ejecuta `php -n -v`: si falta o está viejo el Visual C++
// Redistributable, PHP no arranca. Mejor saberlo ahora que al iniciar el servicio.
// (Es variable solo para los tests.)
var checkPHPRuns = func(job *procutil.Job, dir string) error {
	cmd := exec.Command(filepath.Join(dir, "php.exe"), "-n", "-v")
	cmd.Dir = dir
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := procutil.Start(job, cmd); err != nil {
		return i18n.Wrap(err, "phpdl.doesNotRun", "out", "")
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	var err error
	select {
	case err = <-done:
	case <-time.After(20 * time.Second):
		_ = cmd.Process.Kill()
		err = errors.Join(<-done, i18n.Err("err.timeout", "timeout", "20s"))
	}
	if err != nil {
		return i18n.Wrap(err, "phpdl.doesNotRun", "out", strings.TrimSpace(out.String()))
	}
	return nil
}

// RemovePHP borra una versión de bin/php/ (con su php.ini). No deja borrar la elegida.
func (m *ServiceManager) RemovePHP(name string) error {
	m.opMu.Lock()
	defer m.opMu.Unlock()

	found := false
	for _, v := range PHPVersions() { // name tiene que ser una de las instaladas
		if v.Name == name {
			if v.Selected {
				return i18n.Err("phpdl.inUse")
			}
			found = true
		}
	}
	if !found {
		return i18n.Err("php.versionMissing", "name", name)
	}

	// Primero se renombra: Windows no deja si algún php.exe de esa carpeta está
	// en uso (ej. una terminal), y así no queda borrada a medias.
	dir := config.Path("bin", "php", name)
	trash := config.Path("bin", "php", phpTempPrefix+name)
	_ = os.RemoveAll(trash)
	if err := os.Rename(dir, trash); err != nil {
		return i18n.Wrap(err, "phpdl.removeFailed", "path", dir)
	}
	m.env.Log.Printf("[php] versión borrada: %s", name)
	if err := os.RemoveAll(trash); err != nil {
		m.env.Log.Printf("[php] quedaron restos en %s: %v", trash, err) // se limpian en la próxima descarga
	}
	return nil
}

func cleanPHPTemp() {
	old, _ := filepath.Glob(config.Path("bin", "php", phpTempPrefix+"*"))
	for _, d := range old {
		_ = os.RemoveAll(d)
	}
}
