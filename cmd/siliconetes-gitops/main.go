// Command siliconetes-gitops is the firmware of the GitOps card. It fetches a git repository,
// verifies every object it uses (commit, trees, manifest blobs) with the SHA-1 core, tokenizes the
// manifests with the YAML lexer block, and lets the reconcile engine decide what to create, update,
// scale or prune. The resulting actions go to the Kubernetes API as server-side apply requests.
package main

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"hash/fnv"
	"io"
	"os"
	"os/exec"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/sirupsen/logrus"
	"github.com/tym83/siliconetes/pkg/gitops"
	yaml "gopkg.in/yaml.v3"
)

var (
	repo     = flag.String("repo", "", "git repository URL or path")
	branch   = flag.String("branch", "main", "branch to follow")
	subdir   = flag.String("path", ".", "directory with manifests inside the repository")
	name     = flag.String("name", "default", "name of this source; labels the objects it manages")
	interval = flag.Duration("interval", 5*time.Second, "fetch and reconcile interval")
	cache    = flag.String("cache", "/var/tmp/siliconetes-gitops", "local clone")
	kubectl  = flag.String("kubectl", "kubectl", "kubectl binary")
	kctx     = flag.String("context", "", "kubeconfig context")
	once     = flag.Bool("once", false, "run one pass and exit")
	invNS    = flag.String("inventory-namespace", "kube-system", "namespace of the inventory ConfigMap")
)

const (
	labelSource = "siliconetes.dev/gitops"
	annSpec     = "siliconetes.dev/spec-hash"
	annCommit   = "siliconetes.dev/commit"
)

var opNames = map[uint8]string{1: "CREATE", 2: "UPDATE", 3: "SCALE", 4: "DELETE"}

type object struct {
	id     string // apiVersion|kind|namespace|name
	key    uint32
	spec   uint32
	rep    uint32
	hasRep bool
	doc    map[string]interface{}
	file   string
}

func main() {
	flag.Parse()
	if *repo == "" {
		logrus.Fatal("--repo is required")
	}
	card := gitops.New()
	logrus.Infof("gitops card: reconcile engine with %d entries per table", gitops.Entries())
	var last string
	for {
		if err := pass(card, &last); err != nil {
			logrus.Errorf("pass: %v", err)
		}
		if *once {
			return
		}
		time.Sleep(*interval)
	}
}

func git(args ...string) ([]byte, error) {
	cmd := exec.Command("git", append([]string{"-C", *cache}, args...)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

func fetch() (string, error) {
	if _, err := os.Stat(path.Join(*cache, "HEAD")); err != nil {
		if out, err := exec.Command("git", "clone", "-q", "--bare", *repo, *cache).CombinedOutput(); err != nil {
			return "", fmt.Errorf("clone: %v: %s", err, out)
		}
	} else if _, err := git("fetch", "-q", "origin", "+refs/heads/*:refs/heads/*"); err != nil {
		return "", err
	}
	out, err := git("rev-parse", "refs/heads/"+*branch)
	return strings.TrimSpace(string(out)), err
}

type verifier struct {
	card    *gitops.Card
	objects int
	bytes   int
	cycles  uint64
}

// object reads a git object and checks that the SHA-1 core gives the same id git names it by.
func (v *verifier) object(kind, id string) ([]byte, error) {
	data, err := git("cat-file", kind, id)
	if err != nil {
		return nil, err
	}
	hdr := fmt.Sprintf("%s %d\x00", kind, len(data))
	d, cyc := v.card.SHA1(append([]byte(hdr), data...))
	v.objects++
	v.bytes += len(data) + len(hdr)
	v.cycles += cyc
	if hex.EncodeToString(d[:]) != id {
		return nil, fmt.Errorf("integrity failure: %s %s hashes to %x in the SHA-1 core", kind, id, d)
	}
	return data, nil
}

// tree walks a verified tree object and returns manifest blob ids by path.
func (v *verifier) tree(id, prefix string, files map[string]string) error {
	data, err := v.object("tree", id)
	if err != nil {
		return err
	}
	for len(data) > 0 {
		sp := bytes.IndexByte(data, ' ')
		nul := bytes.IndexByte(data, 0)
		if sp < 0 || nul < sp || len(data) < nul+21 {
			return fmt.Errorf("tree %s: malformed entry", id)
		}
		mode, fname := string(data[:sp]), string(data[sp+1:nul])
		child := hex.EncodeToString(data[nul+1 : nul+21])
		data = data[nul+21:]
		p := path.Join(prefix, fname)
		if mode == "40000" {
			if err := v.tree(child, p, files); err != nil {
				return err
			}
		} else if strings.HasSuffix(fname, ".yaml") || strings.HasSuffix(fname, ".yml") {
			files[p] = child
		}
	}
	return nil
}

func hash32(b []byte) uint32 {
	h := fnv.New32a()
	h.Write(b)
	return h.Sum32()
}

func pass(card *gitops.Card, last *string) error {
	t0 := time.Now()
	commit, err := fetch()
	if err != nil {
		return err
	}
	v := &verifier{card: card}
	cdata, err := v.object("commit", commit)
	if err != nil {
		return err
	}
	var treeID string
	for _, line := range strings.Split(string(cdata), "\n") {
		if strings.HasPrefix(line, "tree ") {
			treeID = strings.TrimPrefix(line, "tree ")
			break
		}
	}
	all := map[string]string{}
	if err := v.tree(treeID, "", all); err != nil {
		return err
	}
	root := path.Clean(*subdir)
	var paths []string
	for p := range all {
		if root == "." || strings.HasPrefix(p, root+"/") {
			paths = append(paths, p)
		}
	}
	sort.Strings(paths)

	// manifests: verified blobs, tokenized by the lexer block
	var desired []*object
	var lexCycles uint64
	var lexBytes, fallback int
	for _, p := range paths {
		src, err := v.object("blob", all[p])
		if err != nil {
			return err
		}
		toks, cyc := card.Lex(src)
		lexCycles += cyc
		lexBytes += len(src)
		docs, err := gitops.Build(src, toks)
		if err != nil {
			// constructs the lexer block flags (anchors, block scalars) go to the firmware parser
			fallback++
			logrus.Warnf("%s: %v; parsed by firmware", p, err)
			docs = nil
			dec := yaml.NewDecoder(bytes.NewReader(src))
			for {
				var d interface{}
				if err := dec.Decode(&d); err == io.EOF {
					break
				} else if err != nil {
					return fmt.Errorf("%s: %v", p, err)
				}
				if d != nil {
					docs = append(docs, d)
				}
			}
		}
		for _, d := range docs {
			m, ok := d.(map[string]interface{})
			if !ok {
				return fmt.Errorf("%s: document is not a mapping", p)
			}
			o, err := newObject(m, p)
			if err != nil {
				return err
			}
			desired = append(desired, o)
		}
	}
	if len(desired) > gitops.Entries() {
		return fmt.Errorf("%d objects exceed the %d entries of the reconcile engine", len(desired), gitops.Entries())
	}

	// observed: the objects this source applied before, read back from the API
	inv, err := readInventory()
	if err != nil {
		return err
	}
	var observed []*object
	for _, id := range inv {
		o, err := observe(id)
		if err != nil {
			return err
		}
		if o != nil {
			observed = append(observed, o)
		}
	}

	byKey := map[uint32]*object{}
	var drows, orows []gitops.Entry
	for _, o := range desired {
		byKey[o.key] = o
		drows = append(drows, gitops.Entry{Key: o.key, Spec: o.spec, Rep: o.rep})
	}
	obsByKey := map[uint32]*object{}
	for _, o := range observed {
		// replicas are compared only where git sets them; elsewhere the cluster owns the count
		if d := byKey[o.key]; d == nil || !d.hasRep {
			o.rep = 0
		}
		obsByKey[o.key] = o
		orows = append(orows, gitops.Entry{Key: o.key, Spec: o.spec, Rep: o.rep})
	}
	acts, rcyc := card.Reconcile(drows, orows)

	if commit != *last || len(acts) > 0 {
		logrus.Infof("commit %s: verified %d git objects (%d bytes) in %d SHA-1 core cycles; lexed %d manifests (%d bytes) in %d cycles, %d by firmware; reconcile pass %d cycles, %d actions",
			commit[:12], v.objects, v.bytes, v.cycles, len(paths), lexBytes, lexCycles, fallback, rcyc, len(acts))
	}
	// The engine reports actions in table order; the API needs dependencies first: namespaces and
	// CRDs before the objects inside them, and deletions after everything else in reverse order.
	sort.SliceStable(acts, func(i, j int) bool { return actRank(acts[i], byKey, obsByKey) < actRank(acts[j], byKey, obsByKey) })
	var errs []error
	for _, a := range acts {
		switch a.Op {
		case gitops.ActCreate, gitops.ActUpdate:
			o := byKey[a.Key]
			logrus.Infof("  %s %s (%s)", opNames[a.Op], o.id, o.file)
			if err := apply(o, commit); err != nil {
				logrus.Errorf("    %v", err)
				errs = append(errs, err)
			}
		case gitops.ActScale:
			o := byKey[a.Key]
			logrus.Infof("  SCALE %s to %d (delta %d)", o.id, o.rep, int32(a.Arg))
			if err := scale(o); err != nil {
				logrus.Errorf("    %v", err)
				errs = append(errs, err)
			}
		case gitops.ActDelete:
			o := obsByKey[a.Key]
			logrus.Infof("  DELETE %s (pruned: no longer in git)", o.id)
			if err := remove(o.id); err != nil {
				logrus.Errorf("    %v", err)
				errs = append(errs, err)
			}
		}
	}
	var ids []string
	for _, o := range desired {
		ids = append(ids, o.id)
	}
	if err := writeInventory(ids); err != nil {
		return err
	}
	if commit != *last || len(acts) > 0 {
		logrus.Infof("pass done in %s wall time, %d of %d actions failed", time.Since(t0).Round(time.Millisecond), len(errs), len(acts))
	}
	if len(errs) > 0 {
		return fmt.Errorf("%d actions failed; they are retried on the next pass", len(errs))
	}
	*last = commit
	return nil
}

// kindRank orders kinds the way they depend on each other when applied.
func kindRank(id string) int {
	parts := strings.Split(id, "|")
	switch parts[1] {
	case "Namespace":
		return 0
	case "CustomResourceDefinition":
		return 1
	case "ServiceAccount", "ClusterRole", "Role", "ConfigMap", "Secret", "PersistentVolumeClaim":
		return 2
	case "ClusterRoleBinding", "RoleBinding", "Service":
		return 3
	}
	return 4
}

func actRank(a gitops.Action, byKey, obsByKey map[uint32]*object) int {
	if a.Op == gitops.ActDelete {
		if o := obsByKey[a.Key]; o != nil {
			return 20 - kindRank(o.id)
		}
		return 20
	}
	if o := byKey[a.Key]; o != nil {
		return kindRank(o.id)
	}
	return 4
}

func str(m map[string]interface{}, k string) string {
	s, _ := m[k].(string)
	return s
}

func newObject(m map[string]interface{}, file string) (*object, error) {
	md, _ := m["metadata"].(map[string]interface{})
	if md == nil || str(md, "name") == "" || str(m, "kind") == "" || str(m, "apiVersion") == "" {
		return nil, fmt.Errorf("%s: object without apiVersion, kind or metadata.name", file)
	}
	o := &object{doc: m, file: file}
	o.id = strings.Join([]string{str(m, "apiVersion"), str(m, "kind"), str(md, "namespace"), str(md, "name")}, "|")
	o.key = hash32([]byte(o.id))
	canon, _ := json.Marshal(m) // encoding/json sorts map keys
	o.spec = hash32(canon)
	if spec, ok := m["spec"].(map[string]interface{}); ok {
		if r, ok := spec["replicas"].(int64); ok {
			o.rep, o.hasRep = uint32(r), true
		}
	}
	return o, nil
}

func kc(args ...string) ([]byte, error) {
	if *kctx != "" {
		args = append([]string{"--context", *kctx}, args...)
	}
	cmd := exec.Command(*kubectl, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return out, fmt.Errorf("kubectl %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

func ref(id string) (kind, ns, n string) {
	p := strings.Split(id, "|")
	group := ""
	if i := strings.Index(p[0], "/"); i > 0 {
		group = "." + p[0][:i]
	}
	return p[1] + group, p[2], p[3]
}

func nsArgs(ns string) []string {
	if ns == "" {
		return nil
	}
	return []string{"-n", ns}
}

func observe(id string) (*object, error) {
	kind, ns, n := ref(id)
	out, err := kc(append([]string{"get", kind, n, "-o", "json", "--ignore-not-found"}, nsArgs(ns)...)...)
	if err != nil {
		return nil, err
	}
	if len(bytes.TrimSpace(out)) == 0 {
		return nil, nil
	}
	var live map[string]interface{}
	if err := json.Unmarshal(out, &live); err != nil {
		return nil, err
	}
	o := &object{id: id, key: hash32([]byte(id))}
	md, _ := live["metadata"].(map[string]interface{})
	ann, _ := md["annotations"].(map[string]interface{})
	var spec uint64
	fmt.Sscanf(str(ann, annSpec), "%x", &spec)
	o.spec = uint32(spec)
	if s, ok := live["spec"].(map[string]interface{}); ok {
		if r, ok := s["replicas"].(float64); ok {
			o.rep, o.hasRep = uint32(r), true
		}
	}
	return o, nil
}

func apply(o *object, commit string) error {
	doc := map[string]interface{}{}
	for k, v := range o.doc {
		doc[k] = v
	}
	md := map[string]interface{}{}
	for k, v := range o.doc["metadata"].(map[string]interface{}) {
		md[k] = v
	}
	labels, _ := md["labels"].(map[string]interface{})
	nl := map[string]interface{}{labelSource: *name}
	for k, v := range labels {
		nl[k] = v
	}
	md["labels"] = nl
	ann, _ := md["annotations"].(map[string]interface{})
	na := map[string]interface{}{annSpec: fmt.Sprintf("%08x", o.spec), annCommit: commit}
	for k, v := range ann {
		na[k] = v
	}
	md["annotations"] = na
	doc["metadata"] = md
	body, _ := json.Marshal(doc)
	args := []string{"apply", "--server-side", "--force-conflicts", "--field-manager=siliconetes-gitops", "-f", "-"}
	if *kctx != "" {
		args = append([]string{"--context", *kctx}, args...)
	}
	cmd := exec.Command(*kubectl, args...)
	cmd.Stdin = bytes.NewReader(body)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("apply %s: %v: %s", o.id, err, out)
	}
	return nil
}

func scale(o *object) error {
	kind, ns, n := ref(o.id)
	_, err := kc(append([]string{"scale", kind, n, fmt.Sprintf("--replicas=%d", o.rep)}, nsArgs(ns)...)...)
	return err
}

func remove(id string) error {
	kind, ns, n := ref(id)
	_, err := kc(append([]string{"delete", kind, n, "--ignore-not-found", "--wait=false"}, nsArgs(ns)...)...)
	return err
}

func invName() string { return "siliconetes-gitops-" + *name }

func readInventory() ([]string, error) {
	out, err := kc("get", "configmap", invName(), "-n", *invNS, "-o", "jsonpath={.data.objects}", "--ignore-not-found")
	if err != nil {
		return nil, err
	}
	s := strings.TrimSpace(string(out))
	if s == "" {
		return nil, nil
	}
	return strings.Split(s, "\n"), nil
}

func writeInventory(ids []string) error {
	cm := map[string]interface{}{
		"apiVersion": "v1", "kind": "ConfigMap",
		"metadata": map[string]interface{}{"name": invName(), "namespace": *invNS},
		"data":     map[string]interface{}{"objects": strings.Join(ids, "\n")},
	}
	body, _ := json.Marshal(cm)
	args := []string{"apply", "--server-side", "--force-conflicts", "--field-manager=siliconetes-gitops", "-f", "-"}
	if *kctx != "" {
		args = append([]string{"--context", *kctx}, args...)
	}
	cmd := exec.Command(*kubectl, args...)
	cmd.Stdin = bytes.NewReader(body)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("inventory: %v: %s", err, out)
	}
	return nil
}
