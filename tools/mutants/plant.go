package main

import (
	"cmp"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"slices"
	"strings"
)

// A mutant is one small bug. Its number switches it on while the tests run.
type mutant struct {
	id     int
	file   string
	line   int
	fn     string
	change string
}

// plantedRuntime is compiled into the package under test. plantedIf forces a condition
// to true or false, planted skips a statement.
const plantedRuntime = `package %s

import (
	"fmt"
	"os"
	"strconv"
	"sync"
)

var (
	plantedID, _   = strconv.Atoi(os.Getenv("` + envMutant + `"))
	plantedHits, _ = os.OpenFile(os.Getenv("` + envHits + `"), os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	plantedSeen    sync.Map
)

func planted(id int) bool {
	if plantedHits != nil {
		if _, seen := plantedSeen.LoadOrStore(id, true); !seen {
			fmt.Fprintln(plantedHits, id)
		}
	}
	return id == plantedID
}

func plantedIf(forceTrue, forceFalse int, v bool) bool {
	t, f := planted(forceTrue), planted(forceFalse)
	return t || !f && v
}
`

type insertion struct {
	at   int
	text string
}

type planter struct {
	file       string
	src        []byte
	fset       *token.FileSet
	fn         string
	next       int
	mutants    []mutant
	insertions []insertion
}

// plant returns src with a switch around every condition and statement that can
// carry a bug. The mutants are numbered from first.
func plant(file string, src []byte, first int) ([]byte, []mutant, error) {
	p := &planter{file: file, src: src, fset: token.NewFileSet(), next: first}
	tree, err := parser.ParseFile(p.fset, file, src, parser.ParseComments)
	if err != nil {
		return nil, nil, err
	}
	for _, d := range tree.Decls {
		if fd, ok := d.(*ast.FuncDecl); ok && fd.Body != nil {
			p.fn = fd.Name.Name
			ast.Inspect(fd.Body, p.visit)
		}
	}

	slices.SortStableFunc(p.mutants, func(a, b mutant) int { return cmp.Compare(a.line, b.line) })
	slices.SortStableFunc(p.insertions, func(a, b insertion) int { return cmp.Compare(a.at, b.at) })
	var out []byte
	last := 0
	for _, in := range p.insertions {
		out = append(append(out, src[last:in.at]...), in.text...)
		last = in.at
	}
	out, err = format.Source(append(out, src[last:]...))
	return out, p.mutants, err
}

func (p *planter) visit(n ast.Node) bool {
	switch s := n.(type) {
	case *ast.IfStmt:
		p.condition(s.Cond)
	case *ast.ForStmt:
		if s.Cond != nil {
			p.wrap(s.Cond, fmt.Sprintf("!planted(%d) && (", p.add(s.Cond, "false")), ")")
		}
	case *ast.SwitchStmt:
		if s.Tag == nil {
			for _, c := range s.Body.List {
				for _, e := range c.(*ast.CaseClause).List {
					p.condition(e)
				}
			}
		}
	case *ast.ReturnStmt:
		for _, r := range s.Results {
			if b, ok := r.(*ast.BinaryExpr); ok && (b.Op.Precedence() <= token.EQL.Precedence()) {
				p.condition(b)
			}
		}
	case *ast.BlockStmt:
		p.statements(s.List)
	case *ast.CaseClause:
		p.statements(s.Body)
	}
	return true
}

// condition plants "always true" and "always false" in each operand of && and ||.
func (p *planter) condition(e ast.Expr) {
	switch x := e.(type) {
	case *ast.ParenExpr:
		p.condition(x.X)
		return
	case *ast.BinaryExpr:
		if x.Op == token.LAND || x.Op == token.LOR {
			p.condition(x.X)
			p.condition(x.Y)
			return
		}
	}
	p.wrap(e, fmt.Sprintf("plantedIf(%d, %d, ", p.add(e, "true"), p.add(e, "false")), ")")
}

func (p *planter) statements(list []ast.Stmt) {
	for _, st := range list {
		switch s := st.(type) {
		case *ast.AssignStmt:
			if s.Tok == token.DEFINE {
				continue
			}
		case *ast.ExprStmt:
			if strings.HasPrefix(p.text(s), "panic(") { // may end a function that returns a value
				continue
			}
		default:
			continue
		}
		p.wrap(st, fmt.Sprintf("if !planted(%d) {", p.add(st, "removed")), "}")
	}
}

func (p *planter) add(n ast.Node, change string) int {
	id := p.next
	p.next++
	code := strings.Join(strings.Fields(p.text(n)), " ")
	p.mutants = append(p.mutants, mutant{id, p.file, p.fset.Position(n.Pos()).Line, p.fn, code + " → " + change})
	return id
}

func (p *planter) wrap(n ast.Node, before, after string) {
	p.insertions = append(p.insertions, insertion{p.offset(n.Pos()), before}, insertion{p.offset(n.End()), after})
}

func (p *planter) offset(pos token.Pos) int { return p.fset.Position(pos).Offset }

func (p *planter) text(n ast.Node) string {
	return string(p.src[p.offset(n.Pos()):p.offset(n.End())])
}
