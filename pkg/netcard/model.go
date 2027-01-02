package netcard

import (
	"fmt"
	"net/netip"
)

// The cluster objects the firmware compiles, reduced to the fields that the network card
// needs. cmd/siliconetes-netcard fills them from the Kubernetes API; tests build them directly.

// Protocol numbers.
const (
	ProtoICMP = 1
	ProtoTCP  = 6
	ProtoUDP  = 17
	ProtoSCTP = 132
)

// ProtoNum maps a Kubernetes protocol name to its IP protocol number ("" is TCP).
func ProtoNum(p string) uint8 {
	switch p {
	case "", "TCP":
		return ProtoTCP
	case "UDP":
		return ProtoUDP
	case "SCTP":
		return ProtoSCTP
	}
	return 0
}

type ContainerPort struct {
	Name     string
	Port     int32
	Protocol string
}

type Pod struct {
	Namespace, Name string
	IP              string
	Node            string
	HostNetwork     bool
	Labels          map[string]string
	Ports           []ContainerPort
}

type Namespace struct {
	Name   string
	Labels map[string]string
}

type Node struct {
	Name string
	IP   string
}

type ServicePort struct {
	Name     string
	Port     int32
	Protocol string
}

type Service struct {
	Namespace, Name string
	ClusterIP       string // "" or "None": no VIP
	Ports           []ServicePort
	Affinity        bool  // sessionAffinity: ClientIP
	AffinityTimeout int32 // seconds
	InternalLocal   bool  // internalTrafficPolicy: Local
}

type EndpointPort struct {
	Name     string
	Port     int32
	Protocol string
}

type Endpoint struct {
	IP                          string
	Node                        string
	Ready, Serving, Terminating bool
}

type EndpointSlice struct {
	Namespace, Service string
	Ports              []EndpointPort
	Endpoints          []Endpoint
}

// Requirement is one matchExpressions entry of a label selector.
type Requirement struct {
	Key      string
	Operator string // In, NotIn, Exists, DoesNotExist
	Values   []string
}

type Selector struct {
	MatchLabels      map[string]string
	MatchExpressions []Requirement
}

type IPBlock struct {
	CIDR   string
	Except []string
}

// Peer is one entry of a from or to list; exactly one of the forms is set.
type Peer struct {
	PodSelector       *Selector
	NamespaceSelector *Selector
	IPBlock           *IPBlock
}

// PolicyPort is one entry of a ports list: Port is empty (all ports), a number or a name.
type PolicyPort struct {
	Protocol string
	Port     string
	EndPort  int32
}

type PolicyRule struct {
	Peers []Peer // empty: any peer
	Ports []PolicyPort
}

type Policy struct {
	Namespace, Name string
	PodSelector     Selector
	Ingress, Egress bool // policyTypes
	IngressRules    []PolicyRule
	EgressRules     []PolicyRule
}

// State is a snapshot of the objects the card firmware watches.
type State struct {
	Self       string // this node
	PodCIDR    string // cluster pod CIDR, e.g. 10.244.0.0/16
	Nodes      []Node
	Namespaces []Namespace
	Pods       []Pod
	Services   []Service
	Slices     []EndpointSlice
	Policies   []Policy
}

// IPv4 helpers.
func ParseIP4(s string) (uint32, bool) {
	a, err := netip.ParseAddr(s)
	if err != nil || !a.Is4() {
		return 0, false
	}
	b := a.As4()
	return uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3]), true
}

func IP4String(v uint32) string {
	return fmt.Sprintf("%d.%d.%d.%d", v>>24, v>>16&255, v>>8&255, v&255)
}

func addr4(v uint32) netip.Addr {
	return netip.AddrFrom4([4]byte{byte(v >> 24), byte(v >> 16), byte(v >> 8), byte(v)})
}
