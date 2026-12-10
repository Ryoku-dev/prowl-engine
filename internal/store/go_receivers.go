package store

import (
	"go/build/constraint"
	"path"
	"strings"
	"time"

	"github.com/go-air/gini"
	"github.com/go-air/gini/z"
)

type goOwner struct {
	id         int64
	file, expr string
}

// receiverOwner proves that every build including the method includes exactly
// one particular owner. Unknown or overly complex constraints remain unlinked.
func receiverOwner(method string, owners []goOwner, remaining *time.Duration) int64 {
	if len(owners) == 0 {
		return 0
	}
	if method == "" && len(owners) == 1 && owners[0].expr == "" {
		return owners[0].id
	}
	parse := func(s string) (constraint.Expr, bool, bool) {
		cgo := strings.HasSuffix(s, ";cgo")
		if cgo {
			s = strings.TrimSuffix(s, ";cgo")
		}
		if s == "" {
			return nil, cgo, true
		}
		if s == "?" {
			return nil, false, false
		}
		x, err := constraint.Parse("//go:build " + s)
		return x, cgo, err == nil
	}
	m, methodCgo, ok := parse(method)
	if !ok {
		return 0
	}
	xs := make([]constraint.Expr, len(owners))
	cgoOwners := make([]bool, len(owners))
	for i := range owners {
		xs[i], cgoOwners[i], ok = parse(owners[i].expr)
		if !ok {
			return 0
		}
	}
	solver := gini.New()
	tags := make(map[string]z.Lit)
	clause := func(lits ...z.Lit) {
		for _, lit := range lits {
			solver.Add(lit)
		}
		solver.Add(z.LitNull)
	}
	var encode func(constraint.Expr) z.Lit
	encode = func(x constraint.Expr) z.Lit {
		switch x := x.(type) {
		case nil:
			lit := solver.Lit()
			clause(lit)
			return lit
		case *constraint.TagExpr:
			tag := x.Tag
			if tag == "boringcrypto" {
				tag = "goexperiment.boringcrypto"
			}
			if lit, ok := tags[tag]; ok {
				return lit
			}
			lit := solver.Lit()
			tags[tag] = lit
			return lit
		case *constraint.NotExpr:
			return encode(x.X).Not()
		case *constraint.AndExpr:
			a, b, out := encode(x.X), encode(x.Y), solver.Lit()
			clause(out.Not(), a)
			clause(out.Not(), b)
			clause(out, a.Not(), b.Not())
			return out
		case *constraint.OrExpr:
			a, b, out := encode(x.X), encode(x.Y), solver.Lit()
			clause(out, a.Not())
			clause(out, b.Not())
			clause(out.Not(), a, b)
			return out
		default:
			panic("unknown Go build expression")
		}
	}
	cgoLit := solver.Lit()
	tagCgo := encode(&constraint.TagExpr{Tag: "cgo"})
	clause(cgoLit.Not(), tagCgo)
	condition := func(x constraint.Expr, cgo bool) z.Lit {
		lit := encode(x)
		if !cgo {
			return lit
		}
		out := solver.Lit()
		clause(out.Not(), lit)
		clause(out.Not(), cgoLit)
		clause(out, lit.Not(), cgoLit.Not())
		return out
	}
	methodLit := condition(m, methodCgo)
	lits := make([]z.Lit, len(xs))
	for i, x := range xs {
		lits[i] = condition(x, cgoOwners[i])
	}
	clause(methodLit)
	// SAT is NP-complete, so timeout returns unknown rather than inventing a link.
	const proofTimeout = 50 * time.Millisecond
	try := func() int {
		if *remaining <= 0 {
			return 0
		}
		timeout := min(proofTimeout, *remaining)
		start := time.Now()
		result := solver.Try(timeout)
		*remaining -= time.Since(start)
		return result
	}
	if try() != 1 {
		return 0
	}
	selected := -1
	for i, lit := range lits {
		if solver.Value(lit) {
			if selected != -1 {
				return 0
			}
			selected = i
		}
	}
	if selected == -1 {
		return 0
	}
	// A counterexample either omits the selected owner or includes another.
	counterexample := []z.Lit{lits[selected].Not()}
	for i, lit := range lits {
		if i != selected {
			counterexample = append(counterexample, lit)
		}
	}
	clause(counterexample...)
	if try() != -1 {
		return 0
	}
	return owners[selected].id
}

// ResolveGoReceiverParents links methods only when a single receiver type is
// present in every applicable build of the method.
func (s *Store) ResolveGoReceiverParents() error {
	return s.writeTransaction(func(tx writeRunner) error {
		type key struct{ dir, pkg, name string }
		owners, production := make(map[key][]goOwner), make(map[key][]goOwner)
		rows, err := tx.Query(`SELECT s.id, f.rel_path, p.package, s.name, COALESCE(c.expr, '?') FROM symbols s JOIN files f ON f.id=s.file_id JOIN go_file_packages p ON p.file_id=f.id LEFT JOIN go_file_constraints c ON c.file_id=f.id WHERE f.lang='go' AND s.kind='type'`)
		if err != nil {
			return err
		}
		for rows.Next() {
			var o goOwner
			var pkg, name string
			if err := rows.Scan(&o.id, &o.file, &pkg, &name, &o.expr); err != nil {
				rows.Close()
				return err
			}
			k := key{path.Dir(o.file), pkg, name}
			owners[k] = append(owners[k], o)
			if !strings.HasSuffix(o.file, "_test.go") {
				production[k] = append(production[k], o)
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()
		type link struct{ child, parent int64 }
		type proofKey struct {
			receiver key
			expr     string
			test     bool
		}
		proofs := make(map[proofKey]int64)
		remaining := 2 * time.Second
		var links []link
		rows, err = tx.Query(`SELECT s.id, f.rel_path, p.package, r.receiver, COALESCE(c.expr, '?') FROM go_method_receivers r JOIN symbols s ON s.id=r.symbol_id JOIN files f ON f.id=s.file_id JOIN go_file_packages p ON p.file_id=f.id LEFT JOIN go_file_constraints c ON c.file_id=f.id ORDER BY f.rel_path, s.start_line, s.id`)
		if err != nil {
			return err
		}
		for rows.Next() {
			var child int64
			var file, pkg, receiver, expr string
			if err := rows.Scan(&child, &file, &pkg, &receiver, &expr); err != nil {
				rows.Close()
				return err
			}
			k := key{path.Dir(file), pkg, receiver}
			test := strings.HasSuffix(file, "_test.go")
			candidates := owners[k]
			if !test {
				candidates = production[k]
			}
			pk := proofKey{k, expr, test}
			parent, found := proofs[pk]
			if !found {
				parent = receiverOwner(expr, candidates, &remaining)
				proofs[pk] = parent
			}
			links = append(links, link{child, parent})
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()
		for _, l := range links {
			var parent any
			if l.parent != 0 {
				parent = l.parent
			}
			if _, err := tx.Exec(`UPDATE symbols SET parent_id=? WHERE id=?`, parent, l.child); err != nil {
				return err
			}
		}
		return nil
	})
}
