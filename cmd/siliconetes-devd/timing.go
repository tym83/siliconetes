package main

import (
	"bufio"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"
)

type logLine struct {
	t     time.Time
	src   string
	event string
	kv    map[string]string
	raw   string
}

func parseLogs(paths ...string) ([]logLine, error) {
	var out []logLine
	for _, p := range paths {
		f, err := os.Open(p)
		if err != nil {
			return nil, err
		}
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 1<<20), 1<<20)
		for sc.Scan() {
			fs := strings.SplitN(sc.Text(), " ", 4)
			if len(fs) < 3 {
				continue
			}
			t, err := time.Parse("2006-01-02T15:04:05.000000Z", fs[0])
			if err != nil {
				continue
			}
			l := logLine{t: t, src: fs[1], event: fs[2], kv: map[string]string{}, raw: sc.Text()}
			if len(fs) == 4 {
				parseKV(fs[3], l.kv)
			}
			out = append(out, l)
		}
		f.Close()
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].t.Before(out[j].t) })
	return out, nil
}

// parseKV splits `k=v k2="quoted v"` pairs.
func parseKV(s string, kv map[string]string) {
	for len(s) > 0 {
		s = strings.TrimLeft(s, " ")
		eq := strings.IndexByte(s, '=')
		if eq < 0 {
			return
		}
		k := s[:eq]
		s = s[eq+1:]
		var v string
		if strings.HasPrefix(s, `"`) {
			end := 1
			for end < len(s) && (s[end] != '"' || s[end-1] == '\\') {
				end++
			}
			v = strings.ReplaceAll(s[1:min(end, len(s))], `\"`, `"`)
			s = s[min(end+1, len(s)):]
		} else {
			sp := strings.IndexByte(s, ' ')
			if sp < 0 {
				sp = len(s)
			}
			v, s = s[:sp], s[sp:]
		}
		kv[k] = v
	}
}

// find returns the index of the first line at or after from that matches.
func find(ls []logLine, from int, m func(l logLine) bool) int {
	for i := max(from, 0); i < len(ls); i++ {
		if m(ls[i]) {
			return i
		}
	}
	return -1
}

func is(src, event string, kv ...string) func(l logLine) bool {
	return func(l logLine) bool {
		if l.src != src || l.event != event {
			return false
		}
		for i := 0; i+1 < len(kv); i += 2 {
			want := kv[i+1]
			got := l.kv[kv[i]]
			if strings.HasPrefix(want, "!") {
				if got == want[1:] {
					return false
				}
			} else if strings.HasPrefix(want, "~") {
				if !strings.Contains(got, want[1:]) {
					return false
				}
			} else if got != want {
				return false
			}
		}
		return true
	}
}

func cmdTiming(args []string) error {
	if len(args) < 2 {
		return fmt.Errorf("usage: timing DEVD_LOG TRACE_LOG")
	}
	ls, err := parseLogs(args...)
	if err != nil {
		return err
	}
	w := os.Stdout
	ms := func(a, b int) string {
		if a < 0 || b < 0 {
			return "n/a"
		}
		return fmt.Sprintf("%.1f ms", float64(ls[b].t.Sub(ls[a].t).Microseconds())/1000)
	}
	at := func(i int) string {
		if i < 0 {
			return "(not found)"
		}
		return ls[i].t.Format("15:04:05.000000")
	}
	row := func(name string, i, ref int) {
		fmt.Fprintf(w, "  %-58s %s  +%s\n", name, at(i), ms(ref, i))
	}
	fmt.Fprintf(w, "GPU hot-plug timing trace (siliconetes-devd timing %s)\n", strings.Join(args, " "))
	fmt.Fprintf(w, "Wall times are UTC receive times on the stand guest; cycle counts come from the Verilated RTL.\n\n")

	// 1. RTL phases
	plug := find(ls, 0, is("devd", "ctl", "op", "plug"))
	fmt.Fprintln(w, "1. Hot-plug in RTL (xbus + gpu_card + evt_fabric), cycles from the insertion pulse")
	for i := plug; i >= 0 && i < len(ls); i++ {
		l := ls[i]
		if l.src == "devd" && l.event == "rtl-phase" && l.kv["event"] == "plug" {
			fmt.Fprintf(w, "  +%-6s %s\n", l.kv["delta"], l.kv["name"])
		}
		if l.src == "devd" && l.event == "card-added" {
			fmt.Fprintf(w, "  card: %s %s, %s MiB, %s MIG slices, enumeration by firmware %s cycles\n",
				l.kv["product"], l.kv["uuid"], l.kv["memoryMiB"], l.kv["migSlices"], l.kv["enumCycles"])
			break
		}
	}

	// 2. plug -> ResourceSlice
	added := find(ls, plug, is("devd", "card-added"))
	pubAdd := find(ls, added, is("devd", "slice-published", "reason", "card-added"))
	seen := find(ls, plug, is("trace", "slice", "devices", "!0"))
	fmt.Fprintln(w, "\n2. Plug to ResourceSlice (wall time)")
	row("ctl plug (fault-injection pulse)", plug, plug)
	row("firmware: ADDED descriptor handled, card enumerated", added, plug)
	row("both ResourceSlices written (devices, counters)", pubAdd, plug)
	row("ResourceSlice with devices seen by a watch", seen, plug)

	// 3a. a pod that was already waiting for a device when the card was plugged
	waiting := -1
	for i := 0; i < seen; i++ {
		if is("trace", "pod", "phase", "Pending", "node", "")(ls[i]) {
			waiting = i
		}
	}
	if waiting >= 0 && seen >= 0 {
		fmt.Fprintln(w, "\n3a. Pod created before the plug (Pending, no device): from the ResourceSlice to the pod")
		row("ResourceSlice with devices seen by a watch", seen, seen)
		row("ResourceClaim allocated by the scheduler", find(ls, seen, is("trace", "claim", "allocated", "!")), seen)
		row("pod bound to a node (spec.nodeName set)", find(ls, seen, is("trace", "pod", "node", "!")), seen)
		row("kubelet plugin: claim prepared (CDI spec written)", find(ls, seen, is("devd", "claim-prepared")), seen)
		row("pod Running", find(ls, seen, is("trace", "pod", "phase", "Running")), seen)
		return nil
	}

	// 3. pod
	podSeen := find(ls, seen, is("trace", "pod", "phase", "Pending"))
	alloc := find(ls, podSeen, is("trace", "claim", "allocated", "!"))
	bound := find(ls, podSeen, is("trace", "pod", "node", "!"))
	prep := find(ls, podSeen, is("devd", "claim-prepared"))
	running := find(ls, podSeen, is("trace", "pod", "phase", "Running"))
	fmt.Fprintln(w, "\n3. ResourceClaim and pod (wall time, from the pod creation)")
	row("pod created (first watch event, Pending)", podSeen, podSeen)
	row("ResourceClaim allocated by the scheduler", alloc, podSeen)
	row("pod bound to a node (spec.nodeName set)", bound, podSeen)
	row("kubelet plugin: claim prepared (CDI spec written)", prep, podSeen)
	row("pod Running", running, podSeen)
	fmt.Fprintf(w, "  ResourceSlice seen -> pod bound: %s; ResourceSlice seen -> pod Running: %s\n", ms(seen, bound), ms(seen, running))

	// 4. fault -> taint -> eviction
	fault := find(ls, running, func(l logLine) bool {
		return l.src == "devd" && l.event == "ctl" && l.kv["op"] != "plug" && l.kv["op"] != "unplug" && l.kv["op"] != "repair"
	})
	health := find(ls, fault, is("devd", "health"))
	taint := find(ls, fault, is("devd", "slice-published", "reason", "health"))
	taintSeen := find(ls, fault, is("trace", "slice", "taints", "~NoExecute"))
	evict := find(ls, fault, func(l logLine) bool {
		return l.src == "trace" && l.event == "pod" && (l.kv["deleting"] == "true" || strings.Contains(l.kv["conditions"], "DisruptionTarget"))
	})
	gone := find(ls, fault, is("trace", "pod", "state", "deleted"))
	fmt.Fprintln(w, "\n4. Fault to taint to eviction (wall time)")
	if fault >= 0 {
		fmt.Fprintf(w, "  fault: %s\n", strings.SplitN(ls[fault].raw, " ", 3)[2])
	}
	row("fault injected", fault, fault)
	row("firmware: fault interrupt claimed, telemetry read", health, fault)
	row("ResourceSlice updated with the device taint", taint, fault)
	row("taint seen by a watch", taintSeen, fault)
	row("pod marked for eviction (DisruptionTarget / deletionTimestamp)", evict, fault)
	row("pod deleted", gone, fault)
	if health >= 0 {
		fmt.Fprintf(w, "  firmware telemetry at the interrupt: %s\n", strings.SplitN(ls[health].raw, " ", 3)[2])
	}

	// 5. unplug
	unplug := find(ls, max(fault, 0), is("devd", "ctl", "op", "unplug"))
	removed := find(ls, unplug, is("devd", "card-removed"))
	pubRm := find(ls, unplug, is("devd", "slice-published", "reason", "card-removed"))
	rmSeen := find(ls, unplug, is("trace", "slice", "devices", "0"))
	fmt.Fprintln(w, "\n5. Unplug to slice removal")
	for i := unplug; i >= 0 && i < len(ls) && i <= removed; i++ {
		if l := ls[i]; l.src == "devd" && l.event == "rtl-phase" && l.kv["event"] == "unplug" {
			fmt.Fprintf(w, "  RTL +%-6s %s\n", l.kv["delta"], l.kv["name"])
		}
	}
	row("ctl unplug (surprise removal)", unplug, unplug)
	row("firmware: REMOVED descriptor handled", removed, unplug)
	if pubRm >= 0 {
		row("empty pool published at generation "+ls[pubRm].kv["generation"], pubRm, unplug)
	}
	row("empty slice seen by a watch (devices=0)", rmSeen, unplug)
	return nil
}
