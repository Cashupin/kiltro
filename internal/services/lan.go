package services

import (
	"net"

	"kiltro/internal/config"
	"kiltro/internal/i18n"
	"kiltro/internal/procutil"
	"kiltro/internal/vhosts"
)

// Direcciones para abrir los sitios desde otro equipo de la red (ej. el teléfono).
//
// El teléfono no conoce "blog.test": ese nombre solo existe en el hosts de esta
// PC. Tiene que entrar por la IP, pero por la IP Nginx no sabe qué sitio mostrar
// (los distingue por el nombre). Por eso, con la red local activada, cada sitio
// escucha además en un puerto propio: http://192.168.1.20:8100, :8101...
//
// Los puertos se guardan en config.json ("lanPorts") para que la dirección de un
// sitio no cambie al agregar o quitar otros. Va por http: el teléfono no confía
// en el certificado de Kiltro.

// assignLANPorts devuelve el puerto de red de cada sitio (por nombre), y guarda
// en config.json los nuevos. nginxRunning: si Nginx ya corre, sus puertos están
// ocupados por él mismo, así que solo se revisa que estén libres los nuevos.
func assignLANPorts(cfg config.Settings, sites []vhosts.Site, nginxRunning bool) (map[string]int, error) {
	// Puertos que no se pueden repartir: los de los servicios y los ya asignados.
	services := map[int]bool{cfg.HTTPPort: true, cfg.HTTPSPort: true, cfg.MySQLPort: true, cfg.RedisPort: true}
	for _, p := range cfg.PHPPorts() {
		services[p] = true
	}
	taken := map[int]bool{}
	saved := map[string]int{}
	for name, p := range cfg.LANPorts {
		saved[name] = p
		taken[p] = true
	}

	ports := map[string]int{}
	changed := false
	next := config.LANBasePort
	for _, s := range sites {
		if s.Tool || s.LocalOnly {
			continue // Adminer nunca se abre a la red
		}
		p, ok := saved[s.Name]
		// Se conserva el que tenía, salvo que ahora lo use otra cosa.
		if ok && !services[p] && (nginxRunning || procutil.CheckPortFree(p) == nil) {
			ports[s.Name] = p
			continue
		}
		for services[next] || taken[next] || procutil.CheckPortFree(next) != nil {
			next++
			if next > 65535 {
				return nil, i18n.Err("err.noLANPort")
			}
		}
		ports[s.Name], saved[s.Name], taken[next] = next, next, true
		changed = true
	}

	if changed {
		if err := config.Update(func(s *config.Settings) { s.LANPorts = saved }); err != nil {
			return nil, err
		}
	}
	return ports, nil
}

// lanIP devuelve la IP de esta PC en la red local (ej. "192.168.1.20"), o "" si
// no hay red. Una PC suele tener varias (Hyper-V, WSL, VPN...): se usa la de la
// conexión que sale a internet, que es la del router donde está el teléfono.
func lanIP() string {
	// "Conectar" por UDP no envía nada: solo hace que Windows elija por qué red
	// saldría. 192.0.2.1 es una dirección reservada para ejemplos (RFC 5737).
	conn, err := net.Dial("udp4", "192.0.2.1:9")
	if err != nil {
		return ""
	}
	defer conn.Close()
	addr, ok := conn.LocalAddr().(*net.UDPAddr)
	if !ok || !addr.IP.IsPrivate() {
		return ""
	}
	return addr.IP.String()
}
