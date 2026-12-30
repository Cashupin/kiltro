package services

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"kiltro/internal/config"
)

// Prueba "Agregar carpeta" con una raíz temporal y sin Nginx corriendo.
func TestAddYRemoveSite(t *testing.T) {
	root, other := t.TempDir(), t.TempDir()
	t.Setenv(config.EnvRoot, root)
	project := filepath.Join(other, "tienda")
	keep := filepath.Join(project, "index.php")
	for _, d := range []string{filepath.Join(root, "www", "blog"), project} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(keep, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	// ReloadSites busca nginx.exe y conf/; sin él corriendo solo escribe los vhosts.
	nginx := filepath.Join(root, "bin", "nginx", "nginx-1.0.0")
	if err := os.MkdirAll(nginx, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nginx, "nginx.exe"), nil, 0o644); err != nil {
		t.Fatal(err)
	}

	m, err := NewManager(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()

	domain, err := m.AddSite("Tienda", project)
	if err != nil || domain != "tienda.test" {
		t.Fatalf("AddSite = %q, %v", domain, err)
	}
	if s, err := m.site("tienda"); err != nil || s.Folder != project || !s.Extra {
		t.Fatalf("site = %+v, %v", s, err)
	}

	// Nombre o carpeta repetidos.
	if _, err := m.AddSite("blog", other); err == nil {
		t.Error("blog ya existe en www/: debería fallar")
	}
	if _, err := m.AddSite("otro", project); err == nil {
		t.Error("la carpeta ya está agregada: debería fallar")
	}
	if _, err := m.CreateSite("tienda"); err == nil {
		t.Error("CreateSite debería chocar con la carpeta agregada")
	}

	// Guardar la pantalla de Configuración no puede borrar la lista.
	next := config.Current()
	next.Sites = nil // el formulario de la UI no la manda
	if _, err := m.SaveSettings(next); err != nil {
		t.Fatal(err)
	}
	if len(config.Current().Sites) != 1 {
		t.Fatal("SaveSettings perdió las carpetas agregadas")
	}

	// Disco desconectado: sigue en la lista de dominios del hosts.
	if err := os.Rename(project, project+"-x"); err != nil {
		t.Fatal(err)
	}
	if d, err := m.siteDomains(); err != nil || !slices.Contains(d, "tienda.test") {
		t.Errorf("siteDomains sin la carpeta = %v, %v", d, err)
	}
	if err := os.Rename(project+"-x", project); err != nil {
		t.Fatal(err)
	}

	if err := m.RemoveSite("blog"); err == nil {
		t.Error("un sitio de www/ no se puede quitar")
	}
	if err := m.RemoveSite("tienda"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatal("quitar el sitio NO debe borrar la carpeta")
	}
	if len(config.Current().Sites) != 0 {
		t.Error("tienda debería haberse quitado de config.json")
	}
}
