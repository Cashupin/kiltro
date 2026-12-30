// Package vhosts escanea la carpeta www/ y genera un vhost de Nginx por proyecto.
//
// Regla: cada subcarpeta directa de www/ es un proyecto y se sirve en <nombre>.test.
// Además están los proyectos de otras rutas que agregó el usuario (ver AddExtra).
package vhosts

import (
	"kiltro/internal/i18n"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// TLD es el dominio local. Siempre .test (nunca .dev ni .local, ver CLAUDE.md).
const TLD = ".test"

// Site es un proyecto encontrado en www/.
type Site struct {
	Name    string `json:"name"`    // nombre normalizado, ej. "mi-blog"
	Domain  string `json:"domain"`  // ej. "mi-blog.test"
	Folder  string `json:"folder"`  // ruta absoluta de la carpeta del proyecto
	Root    string `json:"root"`    // carpeta que sirve Nginx (Folder o Folder\public)
	Laravel bool   `json:"laravel"` // true si se detectó Laravel

	// true si está en otra ruta (la agregó el usuario), no dentro de www/.
	Extra bool `json:"extra"`

	// Sitios "herramienta" que agrega Kiltro (ej. Adminer), no carpetas de www/.
	Tool bool `json:"tool"`
	// Si es true, Nginx solo atiende peticiones desde esta PC (127.0.0.1).
	LocalOnly bool `json:"localOnly"`

	// Dirección para abrirlo desde otro equipo, ej. "http://192.168.1.20:8100".
	// "" si la red local está apagada. La completa el ServiceManager.
	LANURL string `json:"lanUrl"`
}

// Reserved son nombres que usa Kiltro para sus herramientas: una carpeta de
// www/ con ese nombre se ignora (si no, chocaría con la herramienta).
var Reserved = map[string]string{
	"adminer": "Adminer",
}

// Skipped es una carpeta que se ignoró, con el motivo (para loguear/mostrar).
type Skipped struct {
	Folder string `json:"folder"`
	Reason string `json:"reason"`

	// Solo para carpetas de otras rutas: su nombre, para poder quitarla de la
	// lista desde la UI aunque la carpeta ya no exista. "" si es de www/.
	Extra string `json:"extra"`
	// Dominio que se conserva en el hosts aunque la carpeta no esté disponible
	// (ej. disco externo desconectado). Si se quitara, Windows pediría permiso
	// de administrador cada vez que se conecta o desconecta el disco.
	Domain string `json:"-"`
}

// Un nombre válido para un dominio: letras minúsculas, números y guiones,
// sin empezar ni terminar en guion, máximo 63 caracteres (límite de DNS).
var validName = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// Scan recorre las subcarpetas directas de wwwDir y devuelve los sitios
// (ordenados por nombre) y las carpetas ignoradas.
func Scan(wwwDir string) ([]Site, []Skipped, error) {
	entries, err := os.ReadDir(wwwDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil, nil // sin carpeta www = sin sitios
		}
		return nil, nil, i18n.Wrap(err, "err.read", "path", wwwDir)
	}

	var sites []Site
	var skipped []Skipped
	seen := map[string]string{} // nombre normalizado -> carpeta original (para detectar choques)

	for _, e := range entries {
		if !e.IsDir() {
			continue // archivos sueltos en www/ (ej. .gitkeep) no son proyectos
		}
		folder := e.Name()
		if strings.HasPrefix(folder, ".") {
			continue // carpetas ocultas (.git, .idea...) se ignoran sin avisar
		}

		name := normalizeName(folder)
		if !validName.MatchString(name) {
			skipped = append(skipped, Skipped{Folder: folder, Reason: i18n.T("vhosts.badFolder")})
			continue
		}
		if tool, reserved := Reserved[name]; reserved {
			skipped = append(skipped, Skipped{Folder: folder, Reason: i18n.T("vhosts.reserved", "domain", name+TLD, "tool", tool)})
			continue
		}
		if other, dup := seen[name]; dup {
			skipped = append(skipped, Skipped{Folder: folder, Reason: i18n.T("vhosts.clash", "other", other, "domain", name+TLD)})
			continue
		}
		seen[name] = folder

		sites = append(sites, newSite(name, filepath.Join(wwwDir, folder)))
	}

	sortByName(sites)
	return sites, skipped, nil
}

// newSite arma el sitio de una carpeta (y detecta si es Laravel).
func newSite(name, path string) Site {
	site := Site{Name: name, Domain: name + TLD, Folder: path, Root: path}
	if isLaravel(path) {
		site.Laravel = true
		site.Root = filepath.Join(path, "public")
	}
	return site
}

func sortByName(sites []Site) {
	sort.Slice(sites, func(i, j int) bool { return sites[i].Name < sites[j].Name })
}

// AddExtra suma a los sitios de www/ un proyecto que está en otra ruta. Si no
// se puede usar (falta la carpeta, el nombre ya existe...), queda en skipped
// con el motivo y los demás sitios siguen funcionando.
func AddExtra(sites []Site, skipped []Skipped, name, path string) ([]Site, []Skipped) {
	skip := Skipped{Folder: path, Extra: name}

	// config.json se puede editar a mano: se revalida todo.
	if n, err := CheckNewName(name); err != nil || n != name {
		skip.Reason = i18n.T("vhosts.badFolder")
		return sites, append(skipped, skip)
	}
	for _, s := range sites {
		if s.Name == name {
			skip.Reason = i18n.T("vhosts.clash", "other", s.Folder, "domain", name+TLD)
			return sites, append(skipped, skip)
		}
	}
	if err := CheckExtraPath(path); err != nil {
		skip.Reason = err.Error()
		skip.Domain = name + TLD
		return sites, append(skipped, skip)
	}

	site := newSite(name, path)
	site.Extra = true
	sites = append(sites, site)
	sortByName(sites)
	return sites, skipped
}

// CheckExtraPath revisa que una carpeta de otra ruta se pueda servir.
func CheckExtraPath(path string) error {
	if !filepath.IsAbs(path) {
		return i18n.Err("sites.pathAbs")
	}
	// "D:\" entero no: publicaría todo el disco.
	if filepath.Dir(path) == filepath.Clean(path) {
		return i18n.Err("sites.pathRoot")
	}
	// Nginx interpreta "$algo" como una variable y no hay forma de escaparlo:
	// un solo sitio así haría fallar la configuración de todos.
	if strings.Contains(path, "$") {
		return i18n.Err("sites.pathDollar")
	}
	info, err := os.Stat(path)
	if err != nil || !info.IsDir() {
		return i18n.Err("sites.pathMissing")
	}
	return nil
}

// normalizeName convierte el nombre de carpeta en un nombre de dominio:
// "Mi_Proyecto Nuevo" -> "mi-proyecto-nuevo".
func normalizeName(folder string) string {
	n := strings.ToLower(folder)
	n = strings.NewReplacer(" ", "-", "_", "-").Replace(n)
	return n
}

// isLaravel detecta un proyecto Laravel: tiene el archivo `artisan` en la raíz
// y un `public/index.php` (que es lo que hay que servir).
func isLaravel(dir string) bool {
	return fileExists(filepath.Join(dir, "artisan")) &&
		fileExists(filepath.Join(dir, "public", "index.php"))
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// CheckNewName valida el nombre de un sitio nuevo (botón "Nuevo sitio") con
// las mismas reglas que Scan, y devuelve el nombre normalizado, que es el que
// se usa para la carpeta: "Mi Tienda" -> "mi-tienda" (-> mi-tienda.test).
func CheckNewName(name string) (string, error) {
	n := normalizeName(strings.TrimSpace(name))
	if n == "" {
		return "", i18n.Err("vhosts.emptyName")
	}
	if !validName.MatchString(n) {
		return "", i18n.Err("vhosts.badName", "name", name)
	}
	if tool, reserved := Reserved[n]; reserved {
		return "", i18n.Err("vhosts.reserved", "domain", n+TLD, "tool", tool)
	}
	return n, nil
}

// NormalizedName es el nombre de dominio (sin .test) que tendría una carpeta.
func NormalizedName(folder string) string { return normalizeName(folder) }
