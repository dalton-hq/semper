package semperlink

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dalton-hq/semper/internal/link/mobile"
	"github.com/dalton-hq/semper/internal/push"
)

// exported lists a package directory's exported functions and methods, as
// "Func" or "Type.Method", and its exported types.
func exported(t *testing.T, dir string) []string {
	t.Helper()
	fset := token.NewFileSet()
	files, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range f.Decls {
			switch d := d.(type) {
			case *ast.FuncDecl:
				if !d.Name.IsExported() {
					continue
				}
				if d.Recv == nil {
					out = append(out, d.Name.Name)
					continue
				}
				recv := d.Recv.List[0].Type
				if s, ok := recv.(*ast.StarExpr); ok {
					recv = s.X
				}
				out = append(out, recv.(*ast.Ident).Name+"."+d.Name.Name)
			case *ast.GenDecl:
				for _, s := range d.Specs {
					if ts, ok := s.(*ast.TypeSpec); ok && ts.Name.IsExported() {
						out = append(out, "type "+ts.Name.Name)
					}
				}
			}
		}
	}
	slices.Sort(out)
	return out
}

// TestEveryCallOfTheLinkCoreIsBound: gomobile cannot bind an internal
// package (its generated module would import it from outside), so this
// package forwards internal/link/mobile. A call added there and not here
// would never reach the phone.
func TestEveryCallOfTheLinkCoreIsBound(t *testing.T) {
	core := exported(t, filepath.Join("..", "..", "..", "internal", "link", "mobile"))
	bound := exported(t, ".")
	if !slices.Equal(core, bound) {
		t.Errorf("internal/link/mobile exports\n%v\nthis package binds\n%v", core, bound)
	}
}

func TestTheBoundCallsAnswerAsTheCoreDoes(t *testing.T) {
	der, err := NewTLSKey()
	if err != nil || len(der) == 0 {
		t.Fatalf("key %d bytes, %v", len(der), err)
	}
	if _, err := Pair("https://example.com", "Pixel", "android", der, nil, "", nil, 1); err == nil || !strings.Contains(err.Error(), "not a Semper pairing code") {
		t.Errorf("a web link = %v", err)
	}
	if _, err := StartMirror("{}", der); err == nil {
		t.Error("an empty pairing opened a mirror")
	}

	key := bytes.Repeat([]byte{3}, 32)
	sealed, err := push.Seal(key, push.Notice{V: push.Version, InterruptID: "int_1", EntryHash: "h1", Kind: push.KindApprove, Expires: 1})
	if err != nil {
		t.Fatal(err)
	}
	got, err := OpenNotice(key, sealed)
	want, _ := mobile.OpenNotice(key, sealed)
	if err != nil || got != want {
		t.Errorf("notice %s, %v; want %s", got, err, want)
	}

	paired := `{"daemon_id":"d1","device_id":"dev_x","addresses":["127.0.0.1:1"]}`
	b, err := AnswerBytes(paired, "int_1", "h1", true, "req-1", 1765600000000)
	wb, _ := mobile.AnswerBytes(paired, "int_1", "h1", true, "req-1", 1765600000000)
	if err != nil || !bytes.Equal(b, wb) {
		t.Errorf("answer bytes differ: %v", err)
	}
}

type codes []string

func (c *codes) OnCode(code string) { *c = append(*c, code) }

// TestAListenerFromJavaIsTheCoresListener: gomobile hands Java's listener
// in as this package's interface; the core takes it unchanged.
func TestAListenerFromJavaIsTheCoresListener(t *testing.T) {
	var c codes
	var l CodeListener = &c
	var _ mobile.CodeListener = l
	l.OnCode("123456")
	if len(c) != 1 {
		t.Fatal("the listener heard nothing")
	}
}
