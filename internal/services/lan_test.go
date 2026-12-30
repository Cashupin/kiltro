package services

import (
	"net"
	"strconv"
	"testing"

	"kiltro/internal/config"
	"kiltro/internal/vhosts"
)

func TestAssignLANPorts(t *testing.T) {
	t.Setenv(config.EnvRoot, t.TempDir())
	sites := []vhosts.Site{{Name: "adminer", Tool: true, LocalOnly: true}, {Name: "api"}, {Name: "blog"}}

	first, err := assignLANPorts(config.Current(), sites, false)
	if err != nil {
		t.Fatal(err)
	}
	if first["adminer"] != 0 {
		t.Error("Adminer nunca se abre a la red")
	}
	if first["api"] < config.LANBasePort || first["blog"] <= first["api"] {
		t.Fatalf("puertos inesperados: %v", first)
	}

	// Al agregar un sitio (aunque quede primero), los demás conservan su puerto.
	// Con Nginx corriendo los suyos figuran ocupados, y aun así se conservan.
	busy, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(first["blog"])))
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	more := append([]vhosts.Site{{Name: "aaa"}}, sites...)
	second, err := assignLANPorts(config.Current(), more, true)
	if err != nil {
		t.Fatal(err)
	}
	if second["api"] != first["api"] || second["blog"] != first["blog"] {
		t.Errorf("cambiaron los puertos: %v -> %v", first, second)
	}
	if p := second["aaa"]; p == 0 || p == first["api"] || p == first["blog"] {
		t.Errorf("aaa: puerto %d", p)
	}

	// Con Nginx detenido, un puerto que ahora usa otro programa se cambia.
	third, err := assignLANPorts(config.Current(), more, false)
	if err != nil {
		t.Fatal(err)
	}
	if third["blog"] == first["blog"] || third["api"] != first["api"] {
		t.Errorf("solo debía cambiar blog: %v -> %v", first, third)
	}
}
