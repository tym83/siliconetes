package main

import (
	"fmt"
	"hash/crc32"
	"log"
	"net"
	"sync"

	"github.com/tym83/siliconetes/pkg/kvcard"
)

// Manager owns the instances. Every instance runs on its own card (its own
// Verilated kvcard datapath), the way each Valkey object would get a card in
// an expansion slot of the machine.
type Manager struct {
	mu        sync.Mutex
	bindHost  string
	nextPort  int
	trace     bool
	instances map[string]*Instance
}

func newManager(bindHost string, firstPort int, trace bool) *Manager {
	return &Manager{bindHost: bindHost, nextPort: firstPort, trace: trace, instances: map[string]*Instance{}}
}

// Ensure returns the instance with this name, starting it on port (0 = next
// free) with the given password (empty = no AUTH).
func (m *Manager) Ensure(name string, port int, password string) (*Instance, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if in, ok := m.instances[name]; ok {
		in.Password = password
		return in, false, nil
	}
	if port == 0 && m.nextPort != 0 { // nextPort 0: let the system pick a port
		port = m.nextPort
		m.nextPort++
	}
	ln, err := net.Listen("tcp", fmt.Sprintf("%s:%d", m.bindHost, port))
	if err != nil {
		return nil, false, err
	}
	card := kvcard.New(crc32.ChecksumIEEE([]byte(name)) | 1)
	in := newInstance(name, kvcard.NewStore(card), ln.Addr().(*net.TCPAddr).Port)
	in.Password = password
	in.TraceCmds = m.trace
	in.ln = ln
	m.instances[name] = in
	go serve(ln, in)
	log.Printf("instance %s: card powered on (%d slots, %d-byte key heap), listening on %s",
		name, kvcard.Slots, kvcard.HeapWords*8, ln.Addr())
	return in, true, nil
}

// Has reports whether an instance with this name runs.
func (m *Manager) Has(name string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.instances[name]
	return ok
}

// Remove stops accepting connections for an instance and forgets it. The card
// model stays allocated until the process exits, because connections that are
// still open may use it.
func (m *Manager) Remove(name string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if in, ok := m.instances[name]; ok {
		in.ln.Close()
		delete(m.instances, name)
		log.Printf("instance %s: removed", name)
	}
}
