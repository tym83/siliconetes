package main

import (
	"strconv"

	"github.com/tym83/siliconetes/pkg/netcard"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
)

// Conversion of API objects to the firmware's reduced model.

func convPod(p *corev1.Pod) (netcard.Pod, bool) {
	if p.Status.PodIP == "" || p.Status.Phase == corev1.PodSucceeded || p.Status.Phase == corev1.PodFailed {
		return netcard.Pod{}, false
	}
	out := netcard.Pod{Namespace: p.Namespace, Name: p.Name, IP: p.Status.PodIP, Node: p.Spec.NodeName,
		HostNetwork: p.Spec.HostNetwork, Labels: p.Labels}
	for _, c := range p.Spec.Containers {
		for _, cp := range c.Ports {
			out.Ports = append(out.Ports, netcard.ContainerPort{Name: cp.Name, Port: cp.ContainerPort, Protocol: string(cp.Protocol)})
		}
	}
	return out, true
}

func convNode(n *corev1.Node) netcard.Node {
	out := netcard.Node{Name: n.Name}
	for _, a := range n.Status.Addresses {
		if a.Type == corev1.NodeInternalIP {
			if _, ok := netcard.ParseIP4(a.Address); ok {
				out.IP = a.Address
				break
			}
		}
	}
	return out
}

func convService(s *corev1.Service) netcard.Service {
	out := netcard.Service{Namespace: s.Namespace, Name: s.Name, ClusterIP: s.Spec.ClusterIP}
	if s.Spec.Type == corev1.ServiceTypeExternalName {
		out.ClusterIP = ""
	}
	for _, p := range s.Spec.Ports {
		out.Ports = append(out.Ports, netcard.ServicePort{Name: p.Name, Port: p.Port, Protocol: string(p.Protocol)})
	}
	if s.Spec.SessionAffinity == corev1.ServiceAffinityClientIP {
		out.Affinity = true
		if c := s.Spec.SessionAffinityConfig; c != nil && c.ClientIP != nil && c.ClientIP.TimeoutSeconds != nil {
			out.AffinityTimeout = *c.ClientIP.TimeoutSeconds
		}
	}
	if p := s.Spec.InternalTrafficPolicy; p != nil && *p == corev1.ServiceInternalTrafficPolicyLocal {
		out.InternalLocal = true
	}
	return out
}

func convSlice(s *discoveryv1.EndpointSlice) (netcard.EndpointSlice, bool) {
	svc := s.Labels[discoveryv1.LabelServiceName]
	if svc == "" || s.AddressType != discoveryv1.AddressTypeIPv4 {
		return netcard.EndpointSlice{}, false
	}
	out := netcard.EndpointSlice{Namespace: s.Namespace, Service: svc}
	for _, p := range s.Ports {
		ep := netcard.EndpointPort{}
		if p.Name != nil {
			ep.Name = *p.Name
		}
		if p.Port != nil {
			ep.Port = *p.Port
		}
		if p.Protocol != nil {
			ep.Protocol = string(*p.Protocol)
		}
		out.Ports = append(out.Ports, ep)
	}
	for _, e := range s.Endpoints {
		if len(e.Addresses) == 0 {
			continue
		}
		ep := netcard.Endpoint{IP: e.Addresses[0], Ready: e.Conditions.Ready == nil || *e.Conditions.Ready,
			Serving: e.Conditions.Serving == nil || *e.Conditions.Serving, Terminating: e.Conditions.Terminating != nil && *e.Conditions.Terminating}
		if e.NodeName != nil {
			ep.Node = *e.NodeName
		}
		out.Endpoints = append(out.Endpoints, ep)
	}
	return out, true
}

func convSelector(s *metav1.LabelSelector) *netcard.Selector {
	if s == nil {
		return nil
	}
	out := &netcard.Selector{MatchLabels: s.MatchLabels}
	for _, r := range s.MatchExpressions {
		out.MatchExpressions = append(out.MatchExpressions, netcard.Requirement{Key: r.Key, Operator: string(r.Operator), Values: r.Values})
	}
	return out
}

func convPorts(ps []networkingv1.NetworkPolicyPort) []netcard.PolicyPort {
	var out []netcard.PolicyPort
	for _, p := range ps {
		pp := netcard.PolicyPort{Protocol: "TCP"}
		if p.Protocol != nil {
			pp.Protocol = string(*p.Protocol)
		}
		if p.Port != nil {
			if p.Port.Type == intstr.Int {
				pp.Port = strconv.Itoa(int(p.Port.IntVal))
			} else {
				pp.Port = p.Port.StrVal
			}
		}
		if p.EndPort != nil {
			pp.EndPort = *p.EndPort
		}
		out = append(out, pp)
	}
	return out
}

func convPeers(ps []networkingv1.NetworkPolicyPeer) []netcard.Peer {
	var out []netcard.Peer
	for _, p := range ps {
		pe := netcard.Peer{PodSelector: convSelector(p.PodSelector), NamespaceSelector: convSelector(p.NamespaceSelector)}
		if p.IPBlock != nil {
			pe.IPBlock = &netcard.IPBlock{CIDR: p.IPBlock.CIDR, Except: p.IPBlock.Except}
		}
		out = append(out, pe)
	}
	return out
}

func convPolicy(np *networkingv1.NetworkPolicy) netcard.Policy {
	out := netcard.Policy{Namespace: np.Namespace, Name: np.Name, PodSelector: *convSelector(&np.Spec.PodSelector)}
	if len(np.Spec.PolicyTypes) == 0 {
		out.Ingress = true
		out.Egress = len(np.Spec.Egress) > 0
	}
	for _, t := range np.Spec.PolicyTypes {
		switch t {
		case networkingv1.PolicyTypeIngress:
			out.Ingress = true
		case networkingv1.PolicyTypeEgress:
			out.Egress = true
		}
	}
	for _, r := range np.Spec.Ingress {
		out.IngressRules = append(out.IngressRules, netcard.PolicyRule{Peers: convPeers(r.From), Ports: convPorts(r.Ports)})
	}
	for _, r := range np.Spec.Egress {
		out.EgressRules = append(out.EgressRules, netcard.PolicyRule{Peers: convPeers(r.To), Ports: convPorts(r.Ports)})
	}
	return out
}
