package netcard

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// TestMaglevMatchesPythonReference checks the firmware's Maglev build and minimal-disruption
// removal against sim/netcard/netcard_ref.py, the model the RTL testbench was checked with.
func TestMaglevMatchesPythonReference(t *testing.T) {
	names := []string{"10.244.1.11:8080", "10.244.1.12:8080", "10.244.1.13:8080"}
	py := `import sys; sys.path.insert(0, "../../sim/netcard"); import netcard_ref as r
names = sys.argv[1:]
t = r.maglev_build(list(enumerate(names)))
t2 = r.maglev_remove(t, 2, list(enumerate(names))[:2])
print(" ".join(names[i] for i in t)); print(" ".join(names[i] for i in t2))`
	cmd := exec.Command("python3", append([]string{"-c", py}, names...)...)
	cmd.Env = append(os.Environ(), "PYTHONDONTWRITEBYTECODE=1") // leave sim/netcard clean
	out, err := cmd.Output()
	if err != nil {
		t.Skipf("python3 reference not available: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	build := MaglevBuild(names, 64)
	removed := MaglevRemove(build, names[:2])
	if strings.Join(build, " ") != lines[0] || strings.Join(removed, " ") != lines[1] {
		t.Fatalf("Go and Python Maglev differ:\n%v\n%s\n%v\n%s", build, lines[0], removed, lines[1])
	}
	t.Logf("Maglev build (64 slots, 3 backends) and removal of one backend: identical to sim/netcard/netcard_ref.py")
}
