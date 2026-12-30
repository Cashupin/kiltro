package certs

import (
	_ "embed"
	"os"
	"path/filepath"

	"kiltro/internal/config"
	"kiltro/internal/i18n"
)

// Lista de autoridades certificadoras para PHP.
//
// En Windows, el curl de PHP no usa los certificados de Windows: necesita un
// archivo con las autoridades en las que confiar. Sin él, CUALQUIER petición a
// https:// desde curl (y desde Guzzle o el cliente Http de Laravel) falla con
// "unable to get local issuer certificate".
//
// Se usa la lista de Mozilla que publica curl (https://curl.se/docs/caextract.html).
// Va dentro del exe; cómo actualizarla está en docs/RELEASING.md.

//go:embed mozilla-cacert.pem
var mozillaCAs []byte

// PHPBundle es la ruta de la lista que se le pasa a PHP.
func PHPBundle() string { return config.Path("etc", "ssl", "php-cacert.pem") }

// WritePHPBundle escribe esa lista: la de Mozilla más la CA de Kiltro (si ya
// existe), para que un sitio local pueda llamar a otro por https://otro.test.
// Solo la reescribe si cambió.
func WritePHPBundle() error {
	data := append([]byte(nil), mozillaCAs...)
	if ca, err := os.ReadFile(caFile()); err == nil {
		data = append(data, "\n# CA local de Kiltro\n"...)
		data = append(data, ca...)
	}
	path := PHPBundle()
	if old, err := os.ReadFile(path); err == nil && string(old) == string(data) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return i18n.Wrap(err, "err.create", "path", filepath.Dir(path))
	}
	// Temporal + renombrar: PHP puede estar leyéndola en este momento.
	if err := os.WriteFile(path+".tmp", data, 0o644); err != nil {
		return i18n.Wrap(err, "err.write", "path", path)
	}
	if err := os.Rename(path+".tmp", path); err != nil {
		return i18n.Wrap(err, "err.write", "path", path)
	}
	return nil
}
