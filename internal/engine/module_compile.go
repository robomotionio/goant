package engine

// Compile-time half of ES module linking: the import prologue that loads each
// requested module into a hidden local, and the export table that maps an
// exported name to the top-level slot holding it.

// moduleRequest is one entry of [[RequestedModules]]: the registry key, and the
// phase it was asked for in. A deferred request links the module with the rest
// of the graph and then leaves it alone -- what evaluates it is the first touch
// of its namespace, or another request for it that is not deferred.
type moduleRequest struct {
	key      string
	deferred bool
	source   bool // the source phase: loaded, and neither linked nor evaluated
}

// moduleImport is one requested binding of a static import, kept so the link
// phase can resolve it (and reject an unresolvable or ambiguous one) before the
// module is evaluated.
type moduleImport struct {
	specifier  string
	importName string // "" for `import * as ns`
	local      string
	deferred   bool // the declaration was `import defer * as ns`
	source     bool // the declaration was `import source x`
}

// importBinding records where a locally-bound imported name reads from.
type importBinding struct {
	// modName is the hidden local holding the source module's namespace object.
	// It is kept as a name, not a slot, so a reference from a nested function
	// resolves through the ordinary upvalue-capture machinery.
	modName    string
	exportName string // "" for a namespace import (`import * as ns`)
}

// emitImportPrologue loads every statically imported module before the body
// runs, leaving each namespace object in a hidden local, and registers the local
// names those imports bind.
func (c *compiler) emitImportPrologue(stmts []*Node) {
	for _, s := range stmts {
		if s == nil || s.Kind != NImportDecl || s.Right == nil {
			continue
		}
		// The import "type" attribute rides in the same string as the specifier
		// (joinModuleKey): the same file imported as JSON and as source are two
		// different modules, so every place that keys on the specifier — the
		// registry, the hidden local, the link table — must see both.
		spec := joinModuleKey(s.Right.Str, s.Str)
		// Recorded even when the declaration binds nothing (`import "m"` for its
		// side effects only): the module is still a request, so it must be
		// instantiated and linked with the rest of the graph rather than first
		// appearing at run time.
		c.fn.moduleRequests = append(c.fn.moduleRequests,
			moduleRequest{key: spec, deferred: s.Flags&importPhaseDefer != 0, source: s.Flags&importPhaseSource != 0})
		// The phase belongs in the hidden local's NAME, not just in the request:
		// a file imported both ways has two namespaces, and one slot cannot hold
		// both -- they would resolve to whichever declaration came last.
		modName := "*mod:" + spec + "*"
		if s.Flags&importPhaseDefer != 0 {
			modName = "*moddefer:" + spec + "*"
		}
		if s.Flags&importPhaseSource != 0 {
			modName = "*modsource:" + spec + "*"
		}
		slot := c.addLocal(modName, false)
		c.emit(OpConst)
		c.emitU32(uint32(c.constant(c.rt.internString(spec))))
		switch {
		case s.Flags&importPhaseDefer != 0:
			c.emit(OpImportDefer)
		case s.Flags&importPhaseSource != 0:
			c.emit(OpImportSourceSync)
		default:
			c.emit(OpImportSync)
		}
		c.emitOpU16(OpPutLocal, uint16(slot))
		for _, sp := range s.Args {
			if sp == nil || sp.Right == nil {
				continue
			}
			b := importBinding{modName: modName}
			// The hidden local holds what a namespace import binds, and what a source
			// import does.
			if sp.Flags&importBindNamespace == 0 && s.Flags&importPhaseSource == 0 {
				b.exportName = "default"
				if sp.Left != nil {
					b.exportName = sp.Left.Str
				}
			}
			if c.importBindings == nil {
				c.importBindings = map[string]importBinding{}
			}
			c.importBindings[sp.Right.Str] = b
			c.fn.moduleImports = append(c.fn.moduleImports, moduleImport{
				specifier: spec, importName: b.exportName, local: sp.Right.Str,
				deferred: s.Flags&importPhaseDefer != 0,
				source:   s.Flags&importPhaseSource != 0,
			})
		}
	}
}

// compileImportRead emits the read of an imported binding: fetch the source
// module's namespace from its hidden local, then (unless this is a namespace
// import) the named export off it.
func (c *compiler) compileImportRead(b importBinding) {
	if slot := c.resolveLocal(b.modName); slot >= 0 {
		c.emitOpU16(OpGetLocal, uint16(slot))
	} else if uv := c.resolveUpvalue(b.modName); uv >= 0 {
		c.emitOpU16(OpGetUpval, uint16(uv))
	} else {
		c.errorf("unresolved module binding %s", b.modName)
		return
	}
	if b.exportName == "" {
		return
	}
	c.emit(OpImportNamed)
	c.emitU32(uint32(c.constant(c.rt.internString(b.exportName))))
}

// moduleExportEntries maps each exported name to the local binding that backs
// it. Re-export forms (`export … from`, `export *`) have no local and are
// resolved through the source module at run time instead.
func moduleExportEntries(stmts []*Node) map[string]string {
	out := map[string]string{}
	for _, s := range stmts {
		if s == nil || s.Kind != NExport {
			continue
		}
		switch {
		case s.Flags&exDefault != 0:
			// An inferred name (NamedEvaluation gave an anonymous default the name
			// "default") is not a binding, so it still goes through the synthetic one.
			if d := s.Left; d != nil && isDefaultDeclaration(d) {
				out["default"] = d.Str
			} else {
				out["default"] = moduleDefaultName
			}
		case s.Flags&exDecl != 0:
			names := map[string]bool{}
			moduleLocalNames(s.Left, names)
			for n := range names {
				out[n] = n
			}
		case s.Flags&exFrom == 0 && s.Flags&exNamed != 0:
			for _, spec := range s.Args {
				if spec == nil || spec.Right == nil || spec.Left == nil {
					continue
				}
				out[spec.Right.Str] = spec.Left.Str
			}
		}
	}
	return out
}

// indirectExport is an export forwarded from another module: `export { a as b }
// from "m"` re-exports m's `a`, and `export * as ns from "m"` exports m's whole
// namespace. Neither creates a local binding, so these are resolved through the
// source module at run time.
type indirectExport struct {
	specifier  string
	importName string // "*" for a namespace re-export
	// deferred marks a re-exported DEFERRED namespace. Re-exporting one does not
	// undefer it: the module it names still has not run, and whoever receives it
	// is the one who may run it.
	deferred bool
	source   bool // a re-exported `import source` binding
}

// moduleIndirectExports maps each re-exported name to where it comes from.
func moduleIndirectExports(stmts []*Node) map[string]indirectExport {
	out := map[string]indirectExport{}
	for _, s := range stmts {
		if s == nil || s.Kind != NExport || s.Flags&exFrom == 0 || s.Right == nil {
			continue
		}
		spec := joinModuleKey(s.Right.Str, s.Str)
		// `export * as ns from "m"` names the whole namespace; a bare `export *`
		// has no name of its own and is handled as a star re-export instead.
		if s.Flags&exStar != 0 {
			if s.Flags&exNamespace != 0 && len(s.Args) > 0 && s.Args[0].Right != nil {
				out[s.Args[0].Right.Str] = indirectExport{specifier: spec, importName: "*"}
			}
			continue
		}
		for _, spc := range s.Args {
			if spc == nil || spc.Right == nil || spc.Left == nil {
				continue
			}
			out[spc.Right.Str] = indirectExport{specifier: spec, importName: spc.Left.Str}
		}
	}
	return out
}

// moduleRequestList lists [[RequestedModules]] in SOURCE order — every
// `import … from` and every `export … from`, interleaved as written. The order
// is observable: Evaluate() runs the requested modules in it, so a module named
// by an `export … from` between two imports evaluates between them.
//
// Duplicates are kept, because the same module named twice may be named in two
// different phases, and it is the eager one that decides where it evaluates:
// `import defer * as a from "x"; import "y"; import "x"` runs y first.
func moduleRequestList(stmts []*Node) []moduleRequest {
	var out []moduleRequest
	for _, s := range stmts {
		if s == nil || s.Right == nil {
			continue
		}
		if s.Kind == NImportDecl || (s.Kind == NExport && s.Flags&exFrom != 0) {
			out = append(out, moduleRequest{
				key: joinModuleKey(s.Right.Str, s.Str),
				// Only an IMPORT can name a phase. The test has to say so out
				// loud, because import flags and export flags are two numberings
				// of one Flags field -- importPhaseDefer and exFrom are the same
				// bit -- and without the kind check every `export … from` read as
				// a deferred request and its module was linked and never run.
				deferred: s.Kind == NImportDecl && s.Flags&importPhaseDefer != 0,
				source:   s.Kind == NImportDecl && s.Flags&importPhaseSource != 0,
			})
		}
	}
	return out
}

// moduleStarSpecifiers lists the `export * from "…"` specifiers, whose exports
// this module forwards.
func moduleStarSpecifiers(stmts []*Node) []string {
	var out []string
	for _, s := range stmts {
		// `export * as ns from "m"` names m's namespace; it does NOT forward m's
		// individual export names, so only a bare `export *` counts here.
		if s != nil && s.Kind == NExport && s.Flags&exStar != 0 &&
			s.Flags&exNamespace == 0 && s.Right != nil {
			out = append(out, joinModuleKey(s.Right.Str, s.Str))
		}
	}
	return out
}

// lookupImport finds an imported binding by local name, searching outward: a
// nested function inside a module sees the module's imports.
func (c *compiler) lookupImport(name string) (importBinding, bool) {
	for e := c; e != nil; e = e.enclosing {
		if b, ok := e.importBindings[name]; ok {
			return b, true
		}
	}
	return importBinding{}, false
}

// isImportName reports whether a name is bound by a static import in this
// module (or an enclosing one, for a nested function).
func (c *compiler) isImportName(name string) bool {
	_, ok := c.lookupImport(name)
	return ok
}

// moduleDefaultName is the synthetic binding an anonymous `export default` gets;
// it cannot collide with a real name because it is not a valid identifier.
const moduleDefaultName = "*default*"

// mkDefaultBinding wraps an anonymous `export default <expr>` in a declaration
// of moduleDefaultName, so the value is stored where the export table looks.
func mkDefaultBinding(expr *Node) *Node {
	// NamedEvaluation gives an anonymous default export the name "default", not
	// the synthetic binding name. Applying it here wins, because the declaration's
	// own inference only names an expression that is still unnamed.
	nameAnonExpr(expr, "default")
	decl := &Node{Kind: NVarDecl, Left: mkIdent(moduleDefaultName), Right: expr}
	return &Node{Kind: NVar, VarKind: VarLet, Args: []*Node{decl}}
}
