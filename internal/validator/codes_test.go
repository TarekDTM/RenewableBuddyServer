package validator

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// messages collects the messages passed to Check and AddError in the API's
// code. Formatted ones (fmt.Sprintf, concatenation) get their verbs and
// variables replaced by 1, so their shape can still be matched.
func messages(t *testing.T) map[string]string {
	t.Helper()
	found := map[string]string{}
	fset := token.NewFileSet()
	for _, root := range []string{"../../cmd/api", "../../internal"} {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			file, err := parser.ParseFile(fset, path, nil, 0)
			if err != nil {
				return err
			}
			ast.Inspect(file, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok || len(call.Args) < 2 {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok || (sel.Sel.Name != "Check" && sel.Sel.Name != "AddError") {
					return true
				}
				if msg, ok := text(call.Args[len(call.Args)-1]); ok {
					found[msg] = fset.Position(call.Pos()).String()
				}
				return true
			})
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return found
}

var verb = regexp.MustCompile(`%[a-z]`)

// text evaluates a message expression roughly: literals, Sprintf with a
// literal format, and + concatenations. Other expressions give "1".
func text(e ast.Expr) (string, bool) {
	switch x := e.(type) {
	case *ast.BasicLit:
		if x.Kind != token.STRING {
			return "", false
		}
		s, err := strconv.Unquote(x.Value)
		return s, err == nil
	case *ast.BinaryExpr:
		a, okA := text(x.X)
		b, okB := text(x.Y)
		if !okA && !okB {
			return "", false
		}
		if !okA {
			a = "1"
		}
		if !okB {
			b = "1"
		}
		return a + b, true
	case *ast.CallExpr:
		if sel, ok := x.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Sprintf" && len(x.Args) > 0 {
			if f, ok := text(x.Args[0]); ok {
				return verb.ReplaceAllString(f, "1"), true
			}
		}
	}
	return "", false
}

func TestEveryMessageHasACode(t *testing.T) {
	msgs := messages(t)
	if len(msgs) < 50 {
		t.Fatalf("found only %d messages; is the source scan broken?", len(msgs))
	}
	for msg, pos := range msgs {
		if d := Describe(msg); d.Code == "invalid" {
			t.Errorf("%s: no code for %q; add a rule in codes.go", pos, msg)
		}
	}
}

func TestDescribe(t *testing.T) {
	cases := []struct {
		msg  string
		want Detail
	}{
		{"must be provided", Detail{Code: "required"}},
		{"recorded_at must be provided", Detail{Code: "required", Params: map[string]any{"subject": "recorded_at"}}},
		{"must not be more than 100 characters long", Detail{Code: "too_long", Params: map[string]any{"max": 100.0, "unit": "characters"}}},
		{"must be between -90 and 90", Detail{Code: "between", Params: map[string]any{"min": -90.0, "max": 90.0}}},
		{"must be one of: residential, farm", Detail{Code: "one_of", Params: map[string]any{"values": []string{"residential", "farm"}}}},
		{"a user with this email already exists", Detail{Code: "email_taken"}},
		{"something PVGIS said", Detail{Code: "invalid"}},
	}
	for _, c := range cases {
		if got := Describe(c.msg); !reflect.DeepEqual(got, c.want) {
			t.Errorf("Describe(%q) = %#v, want %#v", c.msg, got, c.want)
		}
	}
}
