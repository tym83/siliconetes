package gitops

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"

	yaml "gopkg.in/yaml.v3"
)

// TestBuildMatchesReference builds every manifest through the lexer RTL and the firmware tree
// builder and compares the result with a software YAML parser.
func TestBuildMatchesReference(t *testing.T) {
	files, _ := filepath.Glob("testdata/*.yaml")
	more, _ := filepath.Glob("../../sim/yaml/manifests/*.yaml")
	files = append(files, more...)
	if len(files) == 0 {
		t.Fatal("no manifests")
	}
	c := New()
	for _, f := range files {
		src, _ := os.ReadFile(f)
		toks, cyc := c.Lex(src)
		got, err := Build(src, toks)
		if filepath.Base(f) == "unsupported.yaml" {
			if err == nil {
				t.Errorf("%s: expected the lexer block to flag an unsupported construct", f)
			} else {
				t.Logf("%s: refused as expected: %v", filepath.Base(f), err)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", f, err)
			continue
		}
		var want []interface{}
		dec := yaml.NewDecoder(bytes.NewReader(src))
		for {
			var v interface{}
			if err := dec.Decode(&v); err == io.EOF {
				break
			} else if err != nil {
				t.Fatalf("%s: reference: %v", f, err)
			}
			if v != nil {
				want = append(want, v)
			}
		}
		gj, _ := json.Marshal(got)
		wj, _ := json.Marshal(want)
		if !bytes.Equal(gj, wj) {
			t.Errorf("%s differs:\n got %s\nwant %s", f, gj, wj)
			continue
		}
		t.Logf("%s: %d bytes, %d tokens, %d lexer cycles, %d documents match", filepath.Base(f), len(src), len(toks), cyc, len(got))
	}
}
