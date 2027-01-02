// Command gitops-tokdump prints the YAML lexer tokens of a file (debug aid for the GitOps card).
package main

import (
	"fmt"
	"os"

	"github.com/tym83/siliconetes/pkg/gitops"
)

var names = map[uint8]string{1: "INDENT", 2: "DEDENT", 3: "NL", 4: "DOC", 5: "ITEM", 6: "SCALAR", 7: "KEY", 8: "{", 9: "}", 10: "[", 11: "]", 12: ",", 13: "#", 14: "UNSUP", 15: "EOF"}

func main() {
	b, _ := os.ReadFile(os.Args[1])
	c := gitops.New()
	toks, cyc := c.Lex(b)
	for _, t := range toks {
		s := ""
		if t.Type == gitops.TScalar || t.Type == gitops.TKey {
			s = fmt.Sprintf(" %q", b[t.Off:t.Off+t.Len])
		}
		fmt.Printf("%s%s ", names[t.Type], s)
		if t.Type == gitops.TNewline {
			fmt.Println()
		}
	}
	d, sc := c.SHA1([]byte("blob 6\x00hello\n"))
	fmt.Printf("\n%d tokens, %d cycles; sha1(blob hello)=%x in %d cycles\n", len(toks), cyc, d, sc)
}
