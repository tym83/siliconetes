package main

import (
	"fmt"
	"log"
	"net"
	"path/filepath"
	"strings"
	"sync"

	"github.com/tym83/siliconetes/pkg/pgcard"
	"github.com/tym83/siliconetes/pkg/pgcard/engine"
)

// Instance is one PostgreSQL instance on the card: its own xids, WAL,
// databases and roles, served on its own port. All instances share the card's
// datapath (page buffer, scan_filter, mvcc_vis, crc32c).
type Instance struct {
	Name   string
	Engine *engine.Engine
	Port   int
	ln     net.Listener
}

// Manager owns the card and its instances.
type Manager struct {
	mu        sync.Mutex
	card      *pgcard.Card
	dataDir   string
	bindHost  string
	nextPort  int
	instances map[string]*Instance
}

func newManager(card *pgcard.Card, dataDir, bindHost string, firstPort int) *Manager {
	return &Manager{card: card, dataDir: dataDir, bindHost: bindHost, nextPort: firstPort, instances: map[string]*Instance{}}
}

// Ensure returns the instance with this name, starting it on port (0 = next free).
func (m *Manager) Ensure(name string, port int) (*Instance, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if in, ok := m.instances[name]; ok {
		return in, false, nil
	}
	if port == 0 {
		port = m.nextPort
		m.nextPort++
	}
	dir := ""
	if m.dataDir != "" {
		dir = filepath.Join(m.dataDir, strings.ReplaceAll(name, "/", "_"))
	}
	e, err := engine.New(m.card, dir)
	if err != nil {
		return nil, false, err
	}
	e.Name = name
	ln, err := net.Listen("tcp", fmt.Sprintf("%s:%d", m.bindHost, port))
	if err != nil {
		return nil, false, err
	}
	in := &Instance{Name: name, Engine: e, Port: port, ln: ln}
	m.instances[name] = in
	go serve(ln, in)
	log.Printf("instance %s: listening on %s", name, ln.Addr())
	return in, true, nil
}

// Has reports whether an instance with this name runs on the card.
func (m *Manager) Has(name string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.instances[name]
	return ok
}

// Remove stops an instance and drops its data.
func (m *Manager) Remove(name string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if in, ok := m.instances[name]; ok {
		in.ln.Close()
		delete(m.instances, name)
		log.Printf("instance %s: removed", name)
	}
}
